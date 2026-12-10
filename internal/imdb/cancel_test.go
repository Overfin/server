package imdb

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type cancelAtEOF struct {
	rt     http.RoundTripper
	cancel context.CancelFunc
}

type eofBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b eofBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.cancel()
	}
	return n, err
}

func (c cancelAtEOF) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := c.rt.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, RatingsFile) {
		res.Body = eofBody{res.Body, c.cancel}
	}
	return res, err
}

// Stopped (ctx cancelled) once the last dataset is downloaded: nothing is
// built, and no new file is put in use.
func TestCancelledRefreshStops(t *testing.T) {
	srv := httptest.NewServer(&fakeIMDb{ratings: ratings})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	k := NewKeeper(filepath.Join(t.TempDir(), "imdb"), func(context.Context) (bool, error) { return true, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	k.BaseURL, k.least = srv.URL+"/", 1
	k.Client = &http.Client{Transport: cancelAtEOF{srv.Client().Transport, cancel}}
	err := k.Once(ctx)
	if ctx.Err() == nil {
		t.Skip("not cancelled")
	}
	if err == nil || k.Data() != nil {
		t.Errorf("cancelled refresh went on: err %v, data in use %v", err, k.Data() != nil)
	}
}
