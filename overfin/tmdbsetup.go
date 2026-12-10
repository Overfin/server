package overfin

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// forPage makes errors written for people admin.Problems, which the setup
// page shows as they are; it only says other errors failed, and logs them.
func forPage(err error) error {
	var p problem
	if errors.As(err, &p) {
		return admin.Problem(p)
	}
	return err
}

// checkTMDBToken is TMDB with the operator's token, once TMDB takes it. Its
// errors say what's wrong in plain words.
func checkTMDBToken(ctx context.Context, db *store.Store, token string) (*tmdb.Client, error) {
	c, err := tmdbClient(db, token)
	if err != nil {
		return nil, problem("That isn't a TMDB read access token: it's the long API Read Access Token from your TMDB account's API settings (not the shorter API key).")
	}
	switch err := c.Check(ctx); {
	case errors.Is(err, tmdb.ErrUnauthorized):
		return nil, problem("TMDB refuses that token.")
	case err != nil:
		return nil, problemf("TMDB can't be reached (%v).", err)
	}
	return c, nil
}

// tmdbBase is TMDB's address; tests change it.
var tmdbBase = tmdb.BaseURL

// tmdbClient is TMDB with the operator's token, in the default language.
func tmdbClient(db *store.Store, token string) (*tmdb.Client, error) {
	c, err := tmdb.New(tmdbBase, token)
	if err != nil {
		return nil, err
	}
	// The language last read: a read that fails (the database busy) keeps
	// it, rather than asking TMDB with none, in English, which would be
	// kept as fresh for months.
	var last atomic.Value
	c.Language = func() string {
		l, err := db.TMDBLanguage(context.Background())
		if err != nil {
			l, _ = last.Load().(string)
			return l
		}
		last.Store(l)
		return l
	}
	// The server's languages, the default first: for a title's logo when
	// there's none in the language asked.
	c.Languages = func() []string {
		offered, def, _, err := db.Languages(context.Background())
		if err != nil {
			return nil
		}
		out := []string{def}
		for _, l := range offered {
			if l != def {
				out = append(out, l)
			}
		}
		return out
	}
	return c, nil
}
