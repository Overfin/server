package catalog

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

// countedTitles counts the titles asked of TMDB.
type countedTitles struct {
	*fakeTitles
	asked atomic.Int32
}

func (c *countedTitles) Title(ctx context.Context, kind string, id int) (*tmdb.Full, error) {
	c.asked.Add(1)
	return c.fakeTitles.Title(ctx, kind, id)
}

// A title TMDB doesn't know, wanted at every view, is asked of TMDB once
// a day, not at each.
func TestTextsWantedUnknownAskedOnce(t *testing.T) {
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st.SetLanguages(ctx, []string{"fr-CA", "en-CA"}, "fr-CA")
	src := &countedTitles{fakeTitles: &fakeTitles{}}
	x := NewTexts(func(string) TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), 0, time.Hour)
	go x.Run(ctx)
	gone := []store.TitleRef{{Kind: "movie", Source: "tmdb", ID: "1"}}
	for range 3 {
		x.Want("en-CA", gone)
	}
	// Then one TMDB knows: once its texts are in, the others were seen.
	x.Want("en-CA", []store.TitleRef{{Kind: "series", Source: "tmdb", ID: "1399"}})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok, _ := st.HasTexts(ctx, "en-CA", "series", "1399", time.Now().Add(-time.Hour)); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := src.asked.Load(); n != 2 {
		t.Errorf("TMDB asked %d times, not twice (the unknown once, the series once)", n)
	}
}
