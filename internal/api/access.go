package api

import (
	"context"
	"errors"

	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/store"
)

// What each profile sees is Overfin's to decide (rules 41 and 42): kids profiles
// are held to Overfin's ratings, from TMDB (each title they see has
// certifications in the server's ratings country, all within the
// profile's ceiling for its kind), and any profile may be limited to some
// libraries and have tags hidden from it. Everything a profile reaches is
// checked here, and what Overfin can't check is hidden from a limited
// profile.

// access is what the profile may see; nil when it may see everything.
func (l Library) access(ctx context.Context, p *store.Profile) (*store.Access, error) {
	a := store.AccessOf(p)
	st := l.Provisioner.Store
	acct, err := st.AccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	if p.Categories == nil && acct.Template.Categories == nil {
		return a, nil
	}
	if a == nil {
		a = &store.Access{}
	}
	if p.Categories != nil {
		if a.Categories, err = categoryFilters(ctx, st, p.Categories); err != nil {
			return nil, err
		}
	}
	if acct.Template.Categories != nil {
		if a.TemplateCategories, err = categoryFilters(ctx, st, acct.Template.Categories); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// categoryFilters are the rules of the categories ids, as listings apply
// them; one deleted meanwhile counts for nothing. Never nil.
func categoryFilters(ctx context.Context, st *store.Store, ids []string) ([]*store.CategoryFilter, error) {
	out := []*store.CategoryFilter{}
	for _, id := range ids {
		f, err := st.CategoryFilterOf(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// ceiling is the age a kids profile is held to; nil for others.
func (l Library) ceiling(ctx context.Context, p *store.Profile) (*store.Ceiling, error) {
	a, err := l.access(ctx, p)
	if a == nil || err != nil {
		return nil, err
	}
	return a.Ceiling, nil
}

// allowedLibraries are, of the libraries, those the profile may see.
func (l Library) allowedLibraries(ctx context.Context, p *store.Profile) ([]store.MediaLibrary, error) {
	libs, err := l.Provisioner.Store.MediaLibraries(ctx)
	if err != nil {
		return nil, err
	}
	a, err := l.access(ctx, p)
	if a == nil || err != nil {
		return libs, err
	}
	out := make([]store.MediaLibrary, 0, len(libs))
	for _, lb := range libs {
		if id, err := media.NormalizeID(lb.ID); err == nil && a.GetsLibrary(id) {
			out = append(out, lb)
		}
	}
	return out, nil
}
