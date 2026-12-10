package tmdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TMDB answering, with something that can't be used (another ID, an empty
// answer, no name left once cleaned): ErrUnusable, never ErrNotFound,
// which the catalog reads as "TMDB removed it" (files rematched, a
// collection dropped).
func TestUnusableAnswerIsNotNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/movie/603":
			io.WriteString(w, `{"id":603,"title":"<Untitled>","original_title":"<Untitled>","release_date":"1999-03-30"}`)
		case "/3/collection/2345":
			io.WriteString(w, `{"id":2345,"name":"","parts":[{"id":603,"title":"The Matrix"}]}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"a name cleaned away": func() error { _, err := c.Title(ctx, "movie", 603); return err },
		"an empty answer":     func() error { _, err := c.Title(ctx, "series", 1399); return err },
		"a collection's name": func() error { _, err := c.Collection(ctx, 2345); return err },
		"a collection's ID":   func() error { _, err := c.Collection(ctx, 10); return err },
		// An empty answer for a title's other parts: its ratings and age
		// were wiped, the film taken out of its collection.
		"a release":           func() error { _, err := c.Release(ctx, "movie", 604); return err },
		"a film's collection": func() error { _, err := c.FilmCollection(ctx, 604); return err },
		"a textless poster":   func() error { _, err := c.TextlessPoster(ctx, "movie", 604); return err },
		"a title's images":    func() error { _, err := c.TitleImages(ctx, "movie", 604); return err },
		"a logo":              func() error { _, err := c.Logo(ctx, "movie", 604); return err },
	} {
		if err := call(); !errors.Is(err, ErrUnusable) || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrUnusable", name, err)
		}
	}
}
