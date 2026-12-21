package catalog

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/overfin/server/internal/tmdb"
)

// forgetting is TMDB answering while its token is removed meanwhile
// (store.ForgetTMDB, as the gateway does).
type forgetting struct {
	fakeDune
	forget func()
}

func (f *forgetting) Title(ctx context.Context, kind string, id int) (*tmdb.Full, error) {
	f.forget()
	return f.fakeDune.Title(ctx, kind, id)
}

// A title's page on its way when TMDB's token is removed isn't written
// after the delete (rule 80): it stayed up to 150 days with no token.
func TestTitleNotKeptWhenForgotten(t *testing.T) {
	st := openGoneStore(t)
	ctx := context.Background()
	src := &forgetting{forget: func() {
		if err := st.ForgetTMDB(ctx); err != nil {
			t.Error(err)
		}
	}}
	k := NewTitles(func() TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	k.FetchTitle(ctx, "movie", "500")
	if title, _ := st.TitleByTMDB(ctx, "movie", "500"); title != nil {
		t.Errorf("kept after the token was removed: %+v", title)
	}
}
