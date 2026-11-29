package overfin

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// A library removed is offered to nobody any more: neither the paired
// servers nor the groups it was offered to; the others' offers stay. A
// library made again under its name (the same Jellyfin ID) isn't offered
// by itself.
func TestLibraryRemoveWithdrawsOffers(t *testing.T) {
	ctx := context.Background()
	l, j := libSetup(t)
	j.libs = []fakeLib{{Name: "Films", Type: "movies", Folders: []string{"/media/films"}}, {Name: "Series", Type: "tvshows", Folders: []string{"/media/series"}}}
	films, series := libID("Films"), libID("Series")
	db := l.g.sh.db
	if err := db.SetLibraries(ctx, []store.Library{{ID: films, Item: []byte(`{"Name":"Films","CollectionType":"movies"}`)},
		{ID: series, Item: []byte(`{"Name":"Series","CollectionType":"tvshows"}`)}}); err != nil {
		t.Fatal(err)
	}
	eng, err := msfp.Open(ctx, msfp.Config{Address: "https://a.example.org", Store: db.MSFP(), Name: func() string { return "A" },
		Parts: federationParts, Catalog: store.MSFPCatalog{S: db}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	l.g.sh.fed.engine.Store(eng)
	err = db.MSFP().Update(ctx, func(tx msfp.Tx) error {
		p := msfp.PeerRecord{ID: "p1", Key: wire.NewKey().Public(), State: msfp.Paired, Inbound: msfp.InboundYes, Address: "https://b.example.org"}
		if err := tx.PutPeer(p); err != nil {
			return err
		}
		return tx.(msfp.GroupsTx).PutGroup(msfp.GroupRecord{ID: "g1", Me: "me"})
	})
	if err != nil {
		t.Fatal(err)
	}
	both := []string{films, series}
	if err := eng.SetOffers(ctx, "p1", both); err != nil {
		t.Fatal(err)
	}
	if err := eng.SetGroupOffers(ctx, "g1", both); err != nil {
		t.Fatal(err)
	}

	if err := l.Remove(ctx, "Films"); err != nil {
		t.Fatal(err)
	}
	offered := func(libs []msfp.Library) []string {
		var ids []string
		for _, lib := range libs {
			if lib.Offered {
				ids = append(ids, lib.ID)
			}
		}
		return ids
	}
	// The index still lists Films until its next sync: as a library made
	// again under its name would be.
	if libs, err := eng.Offers(ctx, "p1"); err != nil || !slices.Equal(offered(libs), []string{series}) {
		t.Errorf("offered the paired server: %v, %v", offered(libs), err)
	}
	if libs, err := eng.GroupOffers(ctx, "g1"); err != nil || !slices.Equal(offered(libs), []string{series}) {
		t.Errorf("offered the group: %v, %v", offered(libs), err)
	}
}
