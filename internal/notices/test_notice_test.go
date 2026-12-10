package notices

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/store"
)

// The control panel's test: sent where the settings say, each failure
// said plainly; nowhere chosen, said so; a webhook's address (it may hold
// a token) never in what's said; a redirect not followed; another status
// said by its number.
func TestTestNotice(t *testing.T) {
	ctx := context.Background()
	n, db, m, h, hookURL := setup(t)
	db.CreateUser(ctx, "admin@example.org", true)
	db.CreateUser(ctx, "person@example.org", false)

	if _, err := n.Test(ctx, store.NoticeSettings{}); err == nil || !strings.Contains(err.Error(), "choose where") {
		t.Errorf("nowhere: %v", err)
	}
	got, err := n.Test(ctx, store.NoticeSettings{Admins: true, Webhook: hookURL})
	if err != nil || got != "Sent to the admins' email and the webhook." {
		t.Fatalf("both: %q %v", got, err)
	}
	if sent := m.all(); len(sent) != 1 || sent[0].to != "admin@example.org" {
		t.Errorf("emailed: %+v", sent)
	}
	if posts := h.got(); len(posts) != 1 || posts[0].Event != "test" || posts[0].Account != nil {
		t.Errorf("webhook: %+v", posts)
	}

	// Without Overfin's own sign-in, or without email: the admins' part
	// fails, said why; the webhook still sent.
	n.Managed = false
	if _, err := n.Test(ctx, store.NoticeSettings{Admins: true, Webhook: hookURL}); err == nil ||
		err.Error() != "Sent to the webhook. Failed: the admins' email: only with Overfin's own sign-in." {
		t.Errorf("not managed: %v", err)
	}
	n.Managed, n.Mail = true, func() Sender { return nil }
	if _, err := n.Test(ctx, store.NoticeSettings{Admins: true}); err == nil || !strings.Contains(err.Error(), "email isn't set up") {
		t.Errorf("no email: %v", err)
	}

	// A webhook that redirects, one that fails, one that isn't there.
	redirect := httptest.NewServer(http.RedirectHandler(hookURL, http.StatusFound))
	defer redirect.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer failing.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL + "/api/webhooks/1234/secret-token"
	gone.Close()
	before := len(h.got())
	for address, want := range map[string]string{
		redirect.URL + "/hook": "it answered 302",
		failing.URL:            "it answered 500",
		goneURL:                "the webhook: ",
	} {
		_, err := n.Test(ctx, store.NoticeSettings{Webhook: address})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret-token") {
			t.Errorf("%s: %v", address, err)
		}
	}
	if len(h.got()) != before {
		t.Error("a redirect was followed")
	}
}

type failingMail struct{}

func (failingMail) SendMessage(context.Context, string, mail.Message) error {
	return errors.New("refused")
}

// The admins' email in the test, when no email went (sending failed, or
// no admin has an address): failed, not sent.
func TestTestNoticeNoneSent(t *testing.T) {
	ctx := context.Background()
	n, db, _, _, _ := setup(t)
	if _, err := n.Test(ctx, store.NoticeSettings{Admins: true}); err == nil || !strings.Contains(err.Error(), "none was sent") {
		t.Errorf("no admin: %v", err)
	}
	db.CreateUser(ctx, "admin@example.org", true)
	n.Mail = func() Sender { return failingMail{} }
	if _, err := n.Test(ctx, store.NoticeSettings{Admins: true}); err == nil || !strings.Contains(err.Error(), "none was sent") {
		t.Errorf("sending failed: %v", err)
	}
}

// A webhook that can't be reached is said by the kind of failure, its
// address never: not its host, nor the address dialled (rule 68).
func TestWebhookErrorWithoutAddress(t *testing.T) {
	ctx := context.Background()
	n, _, _, _, _ := setup(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL + "/hook"
	closed.Close()
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsSrv.Close()
	for address, want := range map[string]string{
		closedURL:            "it refused the connection",
		tlsSrv.URL + "/hook": "its certificate isn't valid",
	} {
		_, err := n.Test(ctx, store.NoticeSettings{Webhook: address})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: %v", address, err)
		}
	}
}
