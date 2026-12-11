package overfin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// A change to what a profile may see reaches the gateway as an access
// event, on the stream already open.
func TestEventsAccess(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{7}, 32))
	db, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	acct, prof, err := db.CreateAccount(ctx, "subject", store.NewOwner{Name: "Me"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(eventsHandler(db))
	defer srv.Close()
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(sctx, http.MethodGet, srv.URL+"?since=0", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.Sleep(1500 * time.Millisecond) // the stream has noted where access stands
	if err := db.SetProfileLimits(ctx, acct.ID, prof.ID, store.ProfileLimits{SetLibraries: true, Libraries: []string{"lib1"}, SetTags: true, BlockedTags: nil}); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"access"`) {
			return
		}
	}
	t.Error("no access event")
}

// Revocations come numbered, after the one asked for; a quiet stream pings.
func TestEventsRevokedAndPing(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{7}, 32))
	db, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	was := pingAfter
	pingAfter = 200 * time.Millisecond
	t.Cleanup(func() { pingAfter = was })
	var ids []string
	for range 2 {
		l, _, err := db.CreateLogin(ctx, "subject", nil, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, l.ID)
	}
	for _, id := range ids {
		if err := db.DeleteLogin(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(eventsHandler(db))
	defer srv.Close()
	read := func(since string) (revoked []string, pinged bool) {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(sctx, http.MethodGet, srv.URL+"?since="+since, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var e struct {
				Type string `json:"type"`
				Seq  int64  `json:"seq"`
			}
			json.Unmarshal(sc.Bytes(), &e)
			switch e.Type {
			case "revoked":
				revoked = append(revoked, strconv.FormatInt(e.Seq, 10))
			case "ping":
				return revoked, true
			}
		}
		return revoked, false
	}
	all, pinged := read("0")
	if len(all) != 2 || !pinged {
		t.Fatalf("from the start: %v, pinged %v", all, pinged)
	}
	if after, _ := read(all[0]); len(after) != 1 || after[0] != all[1] {
		t.Errorf("after %s: %v", all[0], after)
	}
	if after, pinged := read(all[1]); len(after) != 0 || !pinged {
		t.Errorf("after the last: %v, pinged %v", after, pinged)
	}
	// Asked from past the last number this database ever gave (it was
	// restored from a backup, the gateway heard of later ones): it starts
	// again, and every revocation comes.
	if again, _ := read("1000"); len(again) != 2 {
		t.Errorf("after a restore: %v", again)
	}
	// Asked from a number this database gave too, but whose revocation
	// isn't the one the gateway heard of (restored, then as many new ones
	// as were lost): it starts again as well. The same one: nothing new.
	last, _ := strconv.ParseInt(all[1], 10, 64)
	h, ok, err := db.RevocationHash(ctx, last)
	if err != nil || !ok {
		t.Fatalf("hash of %d: %v %v", last, ok, err)
	}
	if after, _ := read(all[1] + "&at=" + hex.EncodeToString(h[:8])); len(after) != 0 {
		t.Errorf("the one heard of: %v", after)
	}
	if again, _ := read(all[1] + "&at=00000000deadbeef"); len(again) != 2 {
		t.Errorf("another one under that number: %v", again)
	}
}
