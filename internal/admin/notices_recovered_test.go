package admin

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/overfin/server/internal/notices"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// After -recover-tokens, "a new webhook key is made in Notices"
// (docs/operations.md): the page opens, the old key counted as one to
// replace, and still refused for signing.
func TestNoticesPageAfterRecovery(t *testing.T) {
	ctx := context.Background()
	path := storetest.Path(t)
	oldBox, _ := seal.New(bytes.Repeat([]byte{3}, 32))
	db, err := store.Open(ctx, path, oldBox)
	if err != nil {
		t.Fatal(err)
	}
	db.NewNoticeSecret(ctx)
	db.Close()
	newBox, _ := seal.New(bytes.Repeat([]byte{4}, 32))
	db, err = store.Open(ctx, path, newBox)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p, _ := newPanel(t)
	p.Store = db
	p.Notices = &notices.Notifier{Store: db, Managed: true}
	b := &browser{h: p.Handler(), cookies: map[string]string{}}
	if rec := signIn(t, b); rec.Code != http.StatusSeeOther {
		t.Fatalf("sign in: %d", rec.Code)
	}
	rec := b.do("GET", "/admin/api/notices", "", nil)
	t.Logf("GET: %d %s", rec.Code, rec.Body)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"signed":true`)) {
		t.Error("the Notices page can't load after a recovery, or doesn't offer a new key")
	}
	// Posts aren't sent unsigned meanwhile: the key is still refused.
	if _, _, err := db.NoticeSecret(ctx); !errors.Is(err, store.ErrNoticeSecretUnreadable) {
		t.Errorf("the old key: %v", err)
	}
}
