package notices

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/emails"
	"github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

type sent struct{ to, subject string }

type fakeMail struct {
	mu   sync.Mutex
	sent []sent
}

func (f *fakeMail) SendMessage(_ context.Context, to string, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sent{to, m.Subject})
	return nil
}

func (f *fakeMail) all() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sent(nil), f.sent...)
}

type hook struct {
	mu    sync.Mutex
	posts []Payload
	sigs  []string
	raw   [][]byte
}

func (h *hook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var p Payload
	json.Unmarshal(body, &p)
	h.mu.Lock()
	h.posts, h.sigs, h.raw = append(h.posts, p), append(h.sigs, r.Header.Get("X-Overfin-Signature")), append(h.raw, body)
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (h *hook) got() []Payload {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Payload(nil), h.posts...)
}

func setup(t *testing.T) (*Notifier, *store.Store, *fakeMail, *hook, string) {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{5}, 32))
	db, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := &hook{}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &fakeMail{}
	n := &Notifier{Store: db, Emails: &emails.Writer{Store: db, Logger: logger}, Managed: true, Site: "https://example.org/",
		Logger: logger, Mail: func() Sender { return m }}
	return n, db, m, h, srv.URL
}

// An account whose access ends soon is noticed once per end date, to the
// admins and the webhook (signed), and its person is warned; ended, it's
// noticed again.
func TestExpiry(t *testing.T) {
	ctx := context.Background()
	n, db, m, h, url := setup(t)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	admin, _ := db.CreateUser(ctx, "admin@example.org", true)
	person, _ := db.CreateUser(ctx, "alex@example.org", false)
	_ = admin
	acct, _, _ := db.CreateAccount(ctx, person.Subject, store.NewOwner{Name: "Alex"})
	db.SetAccountExpiry(ctx, acct.ID, now.Add(3*24*time.Hour))
	// Another, with no end, and one ending later than the days set.
	db.CreateAccount(ctx, "nobody", store.NewOwner{Name: "B"})
	far, _, _ := db.CreateAccount(ctx, "far", store.NewOwner{Name: "C"})
	db.SetAccountExpiry(ctx, far.ID, now.AddDate(0, 0, 30))

	// Off: nothing.
	if err := n.Check(ctx, now); err != nil || len(h.got()) != 0 || len(m.all()) != 0 {
		t.Fatalf("off: %v %v %v", err, h.got(), m.all())
	}
	db.SetNoticeSettings(ctx, store.NoticeSettings{Expiring: true, Expired: true, Days: 7, Admins: true, Webhook: url, Person: true})
	key, _ := db.NewNoticeSecret(ctx)
	if err := n.Check(ctx, now); err != nil {
		t.Fatal(err)
	}
	posts := h.got()
	if len(posts) != 1 || posts[0].Event != "account.expiring" || posts[0].Account.Name != "alex@example.org" ||
		!strings.Contains(posts[0].Text, "November 4, 2026") || posts[0].Text != posts[0].Content {
		t.Fatalf("webhook: %+v", posts)
	}
	if !bytes.Contains(h.raw[0], []byte(`"allowed_mentions":{"parse":[]}`)) {
		t.Errorf("mentions allowed: %s", h.raw[0])
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(h.raw[0])
	if h.sigs[0] != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("signature: %s", h.sigs[0])
	}
	mails := m.all()
	if len(mails) != 2 {
		t.Fatalf("emails: %+v", mails)
	}
	for _, s := range mails {
		switch s.to {
		case "admin@example.org":
			if !strings.Contains(s.subject, "alex@example.org") {
				t.Errorf("to the admin: %q", s.subject)
			}
		case "alex@example.org":
			if s.subject != "Your access to Overfin ends on November 4, 2026" {
				t.Errorf("to the person: %q", s.subject)
			}
		default:
			t.Errorf("to %s", s.to)
		}
	}

	// Once.
	n.Check(ctx, now.Add(time.Hour))
	if len(h.got()) != 1 || len(m.all()) != 2 {
		t.Errorf("again: %d posts, %d emails", len(h.got()), len(m.all()))
	}
	// Given more time, noticed again when that nears.
	db.SetAccountExpiry(ctx, acct.ID, now.AddDate(0, 0, 10))
	n.Check(ctx, now.AddDate(0, 0, 4))
	if posts := h.got(); len(posts) != 2 || posts[1].Event != "account.expiring" {
		t.Errorf("after more time: %+v", posts)
	}
	// Ended.
	n.Check(ctx, now.AddDate(0, 0, 11))
	if posts := h.got(); len(posts) != 3 || posts[2].Event != "account.expired" {
		t.Errorf("ended: %+v", posts)
	}
	// A disabled account is left alone.
	db.SetAccountExpiry(ctx, far.ID, now.AddDate(0, 0, 12))
	db.SetAccountDisabled(ctx, far.ID, true)
	n.Check(ctx, now.AddDate(0, 0, 11))
	if len(h.got()) != 3 {
		t.Errorf("disabled: %+v", h.got())
	}
}

// Notices that go by email wait for email to be set up: switched on before
// it, they're sent once it is, not lost.
func TestExpiryWaitsForEmail(t *testing.T) {
	ctx := context.Background()
	n, db, m, _, _ := setup(t)
	var on bool
	n.Mail = func() Sender {
		if on {
			return m
		}
		return nil
	}
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	db.CreateUser(ctx, "admin@example.org", true)
	person, _ := db.CreateUser(ctx, "alex@example.org", false)
	acct, _, _ := db.CreateAccount(ctx, person.Subject, store.NewOwner{Name: "Alex"})
	db.SetAccountExpiry(ctx, acct.ID, now.Add(3*24*time.Hour))
	db.SetNoticeSettings(ctx, store.NoticeSettings{Expiring: true, Days: 7, Admins: true, Person: true})
	if err := n.Check(ctx, now); err != nil {
		t.Fatal(err)
	}
	on = true
	if err := n.Check(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if mails := m.all(); len(mails) != 2 {
		t.Errorf("once email is set up: %+v", mails)
	}
}

// A new account is noticed when the settings say so.
func TestJoined(t *testing.T) {
	ctx := context.Background()
	n, db, _, h, url := setup(t)
	acct, _, _ := db.CreateAccount(ctx, "s", store.NewOwner{Name: "Sam"})
	db.SetNoticeSettings(ctx, store.NoticeSettings{Joined: true, Days: 7, Webhook: url})
	n.Joined(acct)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.got()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if posts := h.got(); len(posts) != 1 || posts[0].Event != "account.joined" || posts[0].Account.Name != "Sam" || h.sigs[0] != "" {
		t.Errorf("joined: %+v %q", posts, h.sigs)
	}
}

func TestCheckWebhook(t *testing.T) {
	for _, ok := range []string{"", "https://discord.com/api/webhooks/1/x", "http://192.168.1.5:8080/overfin"} {
		if err := CheckWebhook(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x", "file:///etc/passwd", "https://", "https://u:p@example.org/", "not a url", "https://x/" + strings.Repeat("a", 2100)} {
		if CheckWebhook(bad) == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// An account made from an invitation: the admins' notice names the
// invitation it came from, and the person by their email.
func TestJoinedFromInvitation(t *testing.T) {
	ctx := context.Background()
	n, db, m, _, _ := setup(t)
	db.CreateUser(ctx, "admin@example.org", true)
	person, _ := db.CreateUser(ctx, "bob@example.org", false)
	acct, _, _ := db.CreateAccount(ctx, person.Subject, store.NewOwner{Name: "Bobby"})
	db.SetAccountLabel(ctx, acct.ID, "Bob")
	acct, _ = db.AccountByID(ctx, acct.ID)
	db.SetNoticeSettings(ctx, store.NoticeSettings{Joined: true, Days: 7, Admins: true})
	n.Joined(acct)
	deadline := time.Now().Add(5 * time.Second)
	for len(m.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := m.all(); len(got) != 1 || got[0].to != "admin@example.org" || got[0].subject != "An account was created from invitation Bob" {
		t.Errorf("joined from an invitation: %+v", got)
	}
}

// The admins' email and the webhook are recorded apart: with both on and
// email not set up yet, the webhook gets the notice, and the admins get
// it once email is, the webhook not again.
func TestEmailAndWebhookApart(t *testing.T) {
	ctx := context.Background()
	n, db, m, h, url := setup(t)
	var on bool
	n.Mail = func() Sender {
		if on {
			return m
		}
		return nil
	}
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	db.CreateUser(ctx, "admin@example.org", true)
	acct, _, _ := db.CreateAccount(ctx, "s", store.NewOwner{Name: "Alex"})
	db.SetAccountExpiry(ctx, acct.ID, now.Add(3*24*time.Hour))
	db.SetNoticeSettings(ctx, store.NoticeSettings{Expiring: true, Days: 7, Admins: true, Webhook: url})
	if err := n.Check(ctx, now); err != nil || len(h.got()) != 1 || len(m.all()) != 0 {
		t.Fatalf("before email: %v, %d posts, %d emails", err, len(h.got()), len(m.all()))
	}
	on = true
	if err := n.Check(ctx, now.Add(time.Hour)); err != nil || len(h.got()) != 1 || len(m.all()) != 1 {
		t.Errorf("once email is set up: %v, %d posts, %+v", err, len(h.got()), m.all())
	}
}

// deletingStore deletes the first account due, as an admin might during
// a check.
type deletingStore struct {
	*store.Store
}

func (d deletingStore) NoticesDue(ctx context.Context, kind string, from, until time.Time) ([]*store.Account, error) {
	due, err := d.Store.NoticesDue(ctx, kind, from, until)
	if err == nil && len(due) > 0 {
		d.Store.DeleteAccount(ctx, due[0].ID)
	}
	return due, err
}

// failingStore can't read the languages: no notice's words are written.
type failingStore struct {
	*store.Store
	fail *bool
}

func (f failingStore) Languages(ctx context.Context) ([]string, string, bool, error) {
	if *f.fail {
		return nil, "", false, io.ErrUnexpectedEOF
	}
	return f.Store.Languages(ctx)
}

// An account deleted during a check is skipped, the others still noticed;
// a notice whose words couldn't be written isn't recorded, and goes at
// the next check.
func TestCheckSkipsAndRetries(t *testing.T) {
	ctx := context.Background()
	n, db, _, h, url := setup(t)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for i, name := range []string{"Ann", "Bob"} {
		a, _, _ := db.CreateAccount(ctx, name, store.NewOwner{Name: name})
		db.SetAccountExpiry(ctx, a.ID, now.Add(time.Duration(i+1)*24*time.Hour))
	}
	db.SetNoticeSettings(ctx, store.NoticeSettings{Expiring: true, Days: 7, Webhook: url})
	n.Store = deletingStore{db}
	if err := n.Check(ctx, now); err != nil {
		t.Fatalf("an account deleted during the check: %v", err)
	}
	if posts := h.got(); len(posts) != 2 || posts[1].Account.Name != "Bob" {
		t.Fatalf("after one deleted: %+v", posts)
	}

	c, _, _ := db.CreateAccount(ctx, "Cy", store.NewOwner{Name: "Cy"})
	db.SetAccountExpiry(ctx, c.ID, now.Add(2*24*time.Hour))
	fail := true
	n.Store = failingStore{db, &fail}
	if err := n.Check(ctx, now); err != nil || len(h.got()) != 2 {
		t.Fatalf("words not written: %v, %d posts", err, len(h.got()))
	}
	fail = false
	if err := n.Check(ctx, now.Add(time.Hour)); err != nil || len(h.got()) != 3 || h.got()[2].Account.Name != "Cy" {
		t.Errorf("at the next check: %v, %+v", err, h.got())
	}
}

// A name's markup shows as written in Slack and Discord: no mention, no
// masked link.
func TestWebhookTextEscaped(t *testing.T) {
	ctx := context.Background()
	n, db, _, h, url := setup(t)
	acct, _, _ := db.CreateAccount(ctx, "s", store.NewOwner{Name: "<@U123> [here](https://evil.example)"})
	db.SetNoticeSettings(ctx, store.NoticeSettings{Joined: true, Days: 7, Webhook: url})
	n.send(ctx, store.NoticeSettings{Joined: true, Webhook: url}, Event{Kind: "joined", Account: acct}, byHook)
	posts := h.got()
	if len(posts) != 1 {
		t.Fatalf("posts: %+v", posts)
	}
	if p := posts[0]; !strings.Contains(p.Text, "&lt;@U123&gt;") || strings.Contains(p.Text, "<@") ||
		!strings.Contains(p.Content, `\[here\]\(https://evil.example\)`) || p.Account.Name != "<@U123> [here](https://evil.example)" {
		t.Errorf("text %q, content %q, name %q", p.Text, p.Content, p.Account.Name)
	}
}
