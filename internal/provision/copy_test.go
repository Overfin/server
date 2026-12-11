package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/personal"
	"github.com/overfin/server/internal/store"
)

const (
	aliceUser = "0123456789abcdef0123456789abcdef"
	adminUser = "fedcba9876543210fedcba9876543210" // an administrator there
	alicePass = "alice-password"
	adminPass = "admin-password"
)

// otherServer is the Jellyfin server a history is copied from: it only
// signs in, says its ID and signs out, and records what it's asked.
type otherServer struct {
	mu      sync.Mutex
	logins  []string
	logouts int
	other   int // anything else asked of it
}

func (f *otherServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /System/Info/Public":
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	case "POST /Sessions/Logout":
		f.logouts++
		w.WriteHeader(http.StatusNoContent)
	case "POST /Users/AuthenticateByName":
		var in struct{ Username, Pw string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.logins = append(f.logins, in.Username)
		var id string
		switch {
		case in.Username == "alice" && in.Pw == alicePass:
			id = aliceUser
		case in.Username == "boss" && in.Pw == adminPass:
			id = adminUser
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "token-" + id, "User": map[string]string{"Id": id}})
	default:
		f.other++
		http.NotFound(w, r)
	}
}

// copySetup is a provisioner and the other server.
func copySetup(t *testing.T, group string) (*Provisioner, *otherServer, *personal.Server) {
	t.Helper()
	fake := &otherServer{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	from, err := personal.NewServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return setup(t, group), fake, from
}

// history stands for personal.FromServer: what alice watched, as titles.
func history(_ context.Context, _ *personal.Server, a personal.Auth, userID string) ([]store.Personal, int, error) {
	if a.Token != "token-"+userID {
		return nil, 0, errors.New("read with someone else's token")
	}
	return []store.Personal{{Title: "movie/tmdb/949", Played: true, PlayCount: 2},
		{Title: "series/tmdb/1399/s1/e2", PositionMs: 60_000}}, 1, nil
}

func TestCopyIn(t *testing.T) {
	ctx := context.Background()
	p, fake, from := copySetup(t, "")
	id := identity.Identity{Subject: "alice-subject"}
	copyFrom := func(id identity.Identity, username, password string) (*store.Account, *store.Profile, error) {
		return p.CopyIn(ctx, id, from, username, password, history, nil)
	}

	_, prof, err := copyFrom(id, "alice", alicePass)
	if err != nil {
		t.Fatal(err)
	}
	if !prof.Owner {
		t.Errorf("profile = %+v", prof)
	}
	got, err := p.Store.PersonalStates(ctx, prof.ID, []string{"movie/tmdb/949", "series/tmdb/1399/s1/e2"})
	if err != nil || !got["movie/tmdb/949"].Played || got["movie/tmdb/949"].PlayCount != 2 || got["series/tmdb/1399/s1/e2"].PositionMs != 60_000 {
		t.Errorf("history = %+v, %v", got, err)
	}
	// Overfin signed out there, and asked nothing else of it.
	if fake.logouts != 1 || fake.other != 0 {
		t.Errorf("the other server: %d logouts, %d other requests", fake.logouts, fake.other)
	}

	// Copying again, or creating a fresh account, once one exists.
	if _, _, err := copyFrom(id, "alice", alicePass); !errors.Is(err, ErrAccountExists) {
		t.Errorf("second copy: %v", err)
	}
	if _, _, err := p.Create(ctx, id, nil); !errors.Is(err, ErrAccountExists) {
		t.Errorf("create after a copy: %v", err)
	}
	// Someone else copying alice's history, with her password.
	if _, _, err := copyFrom(identity.Identity{Subject: "other"}, "alice", alicePass); !errors.Is(err, ErrClaimNotAllowed) {
		t.Errorf("copying alice's history twice: %v", err)
	}
	if _, err := p.Store.AccountBySubject(ctx, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Error("an account was made anyway")
	}
	// The other server's administrators copy theirs like anyone.
	if _, _, err := copyFrom(identity.Identity{Subject: "s"}, "boss", adminPass); err != nil {
		t.Errorf("an administrator's copy: %v", err)
	}
}

func TestCopyAttemptsAreLimited(t *testing.T) {
	p, fake, from := copySetup(t, "")
	id := identity.Identity{Subject: "guesser"}
	for i := 0; i < maxFailures; i++ {
		if _, _, err := p.CopyIn(context.Background(), id, from, "alice", "wrong", history, nil); !errors.Is(err, ErrClaimFailed) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Even the right password is refused now, without asking the server.
	before := len(fake.logins)
	if _, _, err := p.CopyIn(context.Background(), id, from, "alice", alicePass, history, nil); !errors.Is(err, ErrRateLimited) {
		t.Errorf("after %d failures: %v, want ErrRateLimited", maxFailures, err)
	}
	if len(fake.logins) != before {
		t.Error("the server was asked despite the limit")
	}
}

// An old account copied once stays copied when the Overfin account it
// went into is deleted: it can't be copied into another (rule 87).
func TestCopyOutlivesTheAccount(t *testing.T) {
	p, _, from := copySetup(t, "")
	ctx := context.Background()
	acct, _, err := p.CopyIn(ctx, identity.Identity{Subject: "first"}, from, "alice", alicePass, history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Store.DeleteAccount(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.CopyIn(ctx, identity.Identity{Subject: "second"}, from, "alice", alicePass, history, nil); !errors.Is(err, ErrClaimNotAllowed) {
		t.Errorf("copied again after its account went: %v", err)
	}
}

// Many identities guessing one person's password there, one try each:
// the limit is per username on the old server too.
func TestCopyAttemptsPerOldUsername(t *testing.T) {
	p, fake, from := copySetup(t, "")
	for i := range maxFailures {
		id := identity.Identity{Subject: fmt.Sprint("guesser-", i)}
		if _, _, err := p.CopyIn(context.Background(), id, from, "alice", "wrong", history, nil); !errors.Is(err, ErrClaimFailed) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	before := len(fake.logins)
	if _, _, err := p.CopyIn(context.Background(), identity.Identity{Subject: "another"}, from, "Alice", "wrong", history, nil); !errors.Is(err, ErrRateLimited) {
		t.Errorf("a new identity, the same username: %v, want ErrRateLimited", err)
	}
	if len(fake.logins) != before {
		t.Error("the server was asked despite the limit")
	}
}

// Wrong tries sent together: the other server is asked no more than the
// limit allows, not once per try.
func TestCopyAttemptsTogetherAreLimited(t *testing.T) {
	p, fake, from := copySetup(t, "")
	id := identity.Identity{Subject: "guesser"}
	var wg sync.WaitGroup
	for range 4 * maxFailures {
		wg.Go(func() { p.CopyIn(context.Background(), id, from, "alice", "wrong", history, nil) })
	}
	wg.Wait()
	fake.mu.Lock()
	asked := len(fake.logins)
	fake.mu.Unlock()
	if asked > maxFailures {
		t.Errorf("the other server was asked %d times, at most %d", asked, maxFailures)
	}
}

func TestCopyRespectsRequiredGroup(t *testing.T) {
	p, fake, from := copySetup(t, "media")
	_, _, err := p.CopyIn(context.Background(), identity.Identity{Subject: "s"}, from, "alice", alicePass, history, nil)
	if !errors.Is(err, ErrNotAllowed) || len(fake.logins) != 0 {
		t.Errorf("err = %v, logins = %v", err, fake.logins)
	}
}

func TestCopyHooks(t *testing.T) {
	ctx := context.Background()
	p, fake, from := copySetup(t, "")

	// Refused before the other server is even asked.
	refuse := &Hooks{Before: func(context.Context) error { return errors.New("no invitation") }}
	if _, _, err := p.CopyIn(ctx, identity.Identity{Subject: "s"}, from, "alice", alicePass, history, refuse); err == nil {
		t.Fatal("the copy went through a refusal")
	}
	if len(fake.logins) != 0 {
		t.Errorf("the other server was asked despite the refusal: %v", fake.logins)
	}

	// A failure afterwards undoes it all, the record of the copy included.
	fail := &Hooks{After: func(context.Context, *store.Account, *store.Profile) error {
		return errors.New("invitation used meanwhile")
	}}
	if _, _, err := p.CopyIn(ctx, identity.Identity{Subject: "s"}, from, "alice", alicePass, history, fail); err == nil {
		t.Fatal("the copy succeeded")
	}
	if _, err := p.Store.AccountBySubject(ctx, "s"); !errors.Is(err, store.ErrNotFound) {
		t.Error("an account was left behind")
	}
	// And it can be done properly afterwards.
	if _, _, err := p.CopyIn(ctx, identity.Identity{Subject: "s"}, from, "alice", alicePass, history, nil); err != nil {
		t.Errorf("a copy after the undo: %v", err)
	}
}

// Someone with an account brings their history into the profile they're
// on, once, merged with what's there; kids profiles can't.
func TestCopyInto(t *testing.T) {
	ctx := context.Background()
	p, fake, from := copySetup(t, "")
	acct, owner, err := p.Create(ctx, identity.Identity{Subject: "me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// What the profile did here already stays.
	if err := p.Store.MergePersonal(ctx, owner.ID, []store.Personal{{Title: "movie/tmdb/949", PlayCount: 5}}); err != nil {
		t.Fatal(err)
	}
	kids := &store.Profile{ID: owner.ID, Kind: "kids"}
	if err := p.CopyInto(ctx, "me", acct.ID, kids, from, "alice", alicePass, history); !errors.Is(err, ErrClaimNotAllowed) || len(fake.logins) != 0 {
		t.Errorf("into a kids profile: %v, logins %v", err, fake.logins)
	}
	if err := p.CopyInto(ctx, "me", acct.ID, owner, from, "alice", alicePass, history); err != nil {
		t.Fatal(err)
	}
	got, _ := p.Store.PersonalStates(ctx, owner.ID, []string{"movie/tmdb/949", "series/tmdb/1399/s1/e2"})
	if !got["movie/tmdb/949"].Played || got["movie/tmdb/949"].PlayCount != 5 || got["series/tmdb/1399/s1/e2"].PositionMs != 60_000 {
		t.Errorf("merged: %+v", got)
	}
	if fake.logouts != 1 {
		t.Errorf("signed out %d times", fake.logouts)
	}
	// Once per account: another login, even a right one, is refused…
	if err := p.CopyInto(ctx, "me", acct.ID, owner, from, "boss", adminPass, history); !errors.Is(err, ErrClaimNotAllowed) {
		t.Errorf("a second copy: %v", err)
	}
	// …until an admin allows it again; alice's account is free again too.
	if n, err := p.Store.ForgetCopies(ctx, acct.ID); err != nil || n != 1 {
		t.Fatalf("ForgetCopies = %d, %v", n, err)
	}
	if _, _, err := p.CopyIn(ctx, identity.Identity{Subject: "someone"}, from, "alice", alicePass, history, nil); err != nil {
		t.Errorf("alice's history, freed: %v", err)
	}
	if err := p.CopyInto(ctx, "me", acct.ID, owner, from, "boss", adminPass, history); err != nil {
		t.Errorf("allowed again: %v", err)
	}
}
