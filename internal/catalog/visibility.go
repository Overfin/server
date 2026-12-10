package catalog

import (
	"context"

	"github.com/overfin/server/internal/store"
)

// Visibility says which of titles a profile with access a (nil: no limits
// at all) may see, on day (YYYY-MM-DD): a title a library has, through its
// copies (libraries, categories, hidden tags, kids limits); one no library
// has, never for a profile limited to some libraries (rule 42), when the
// panel shows the library's only (titles shown "library"), or in a genre
// the panel leaves out, else when it's out as the panel asks (titles
// shown) and, for a kids profile, rated within its limits. One a paired
// server holds for us is judged as one no library has, but counts as out
// and as the library's;
// for a profile with an age limit, only a server the operator trusts
// counts (trustedOnly). A file no one identified, only through its
// copies. Specials neither a library nor a paired server has, and seasons
// without a single episode, never show. With upcoming, a film or a series
// no library has that isn't out yet as the panel asks (its release known)
// is visible too, and marked in soon: a collection's page shows those, to
// be requested once they're out. A series' or a season's episode count
// (Have) is narrowed to what the profile gets.
func Visibility(ctx context.Context, st *store.Store, a *store.Access, titles []*store.TitleInfo, upcoming bool, day string) (out, soon []bool, err error) {
	out = make([]bool, len(titles))
	soon = make([]bool, len(titles))
	if a.TrustedOnly() && !a.Limited() {
		if err := trustedOnly(ctx, st, titles); err != nil {
			return nil, nil, err
		}
	}
	// A season no item of its own has (one only a chosen order makes) is
	// judged by its episodes' copies, as a season folder is by its own.
	var bareSeasons []store.TitleRef
	for _, t := range titles {
		if t.Ref.Kind == "season" && len(t.Items) == 0 && t.Ref.TMDB() != "" {
			bareSeasons = append(bareSeasons, t.Ref)
		}
	}
	seasonCopies := map[string][]string{}
	if len(bareSeasons) > 0 {
		if seasonCopies, err = st.SeasonCopies(ctx, bareSeasons); err != nil {
			return nil, nil, err
		}
	}
	items := func(t *store.TitleInfo) []string {
		if len(t.Items) == 0 && t.Ref.Kind == "season" {
			return seasonCopies[t.Ref.Key()]
		}
		return t.Items
	}
	var copies []string
	for _, t := range titles {
		copies = append(copies, items(t)...)
	}
	var allowed map[string]bool
	if a != nil && len(copies) > 0 {
		if allowed, _, err = st.AllowedItems(ctx, *a, copies); err != nil {
			return nil, nil, err
		}
	}
	// The titles without copies are judged by their release and, for a
	// kids profile, their ratings: read at once for all of them.
	key := func(t *store.TitleInfo) string {
		if t.Ref.Kind == "movie" {
			return "movie/" + t.Ref.TMDB()
		}
		return "series/" + t.Ref.TMDB()
	}
	var bare []string
	for _, t := range titles {
		if (len(items(t)) == 0 || len(t.Peers) > 0) && t.Ref.TMDB() != "" {
			bare = append(bare, key(t))
		}
	}
	shown := ""
	releases := map[string]store.Release{}
	rated := map[string]bool{}
	tagFree := map[string]bool{}
	left := map[string]bool{}
	if len(bare) > 0 && !a.Limited() {
		if shown, err = st.TitlesShown(ctx); err != nil {
			return nil, nil, err
		}
		genres, err := st.GenresLeftOut(ctx)
		if err != nil {
			return nil, nil, err
		}
		if left, err = st.TitlesLeftOut(ctx, genres, bare); err != nil {
			return nil, nil, err
		}
		if shown != "all" && shown != "library" {
			if releases, err = st.TitleReleases(ctx, bare); err != nil {
				return nil, nil, err
			}
		}
		if a != nil && a.Ceiling != nil {
			if rated, err = st.TitlesAllowed(ctx, *a.Ceiling, bare); err != nil {
				return nil, nil, err
			}
		}
		if a != nil && len(a.BlockedTags) > 0 {
			if tagFree, err = st.TitlesTagFree(ctx, a.BlockedTags, bare); err != nil {
				return nil, nil, err
			}
		}
	}
	for i, t := range titles {
		k := key(t)
		part := t.Ref.Kind == "season" || t.Ref.Kind == "episode"
		// Held for us by a paired server (ROADMAP.md milestone 6): judged
		// as a title no library has, but out already.
		held := len(t.Peers) > 0
		if own := items(t); len(own) > 0 {
			out[i] = a == nil
			for _, id := range own {
				out[i] = out[i] || allowed[id]
			}
			if out[i] || !held {
				continue
			}
		}
		switch {
		case a.Limited():
			continue // limited to some libraries or categories: only what they have
		case shown == "library" && !held:
			continue // the panel shows the library's only (a paired server's count)
		case held && !t.Known:
			continue // TMDB's page of it isn't kept yet: nothing to show
		case t.Ref.Kind == "item" || t.Ref.TMDB() == "":
			continue // nothing to show but its copies, and it has none
		case !held && part && t.Ref.Season == 0 && (t.Ref.Kind == "episode" || t.Have == 0):
			continue // specials: only those a library has, and their season
		case t.Ref.Kind == "season" && t.Have == 0 && t.Listed == 0:
			continue // a season without a single episode
		case left[k]:
			continue // in a genre the server leaves out
		}
		// Out yet, as the panel asks (titles shown): a season or an episode
		// once aired, its series or a film once released, or once it can
		// be watched at home. Not known yet means not out.
		notOut := false
		if shown != "all" && !held {
			if part && (t.AirDate == "" || t.AirDate > day) {
				continue
			}
			r, ok := releases[k]
			atHome := r.AtHome != "" && r.AtHome <= day
			if !ok || (shown == "home" && !atHome) || (shown == "released" && !atHome && (r.Released == "" || r.Released > day)) {
				if !upcoming || !ok || part {
					continue
				}
				notOut = true
			}
		}
		// A kids profile: only what's rated within its limits.
		if a != nil && a.Ceiling != nil && !rated[k] {
			continue
		}
		// Tags hidden: only what's known to carry none of them (rule 42).
		if a != nil && len(a.BlockedTags) > 0 && !tagFree[k] {
			continue
		}
		out[i] = true
		soon[i] = notOut
	}
	// A profile limited to some libraries or categories has of a series or
	// a season only the episodes those have: its counts and availability
	// say nothing of the others', nor of paired servers' (rules 42, 43).
	if a.Limited() {
		var refs []store.TitleRef
		for i, t := range titles {
			if out[i] && (t.Ref.Kind == "series" || t.Ref.Kind == "season") {
				refs = append(refs, t.Ref)
			}
		}
		if len(refs) > 0 {
			counts, err := st.AllowedEpisodes(ctx, *a, refs)
			if err != nil {
				return nil, nil, err
			}
			for i, t := range titles {
				if n, ok := counts[t.Ref.Key()]; ok && out[i] {
					t.Have = n
				}
			}
		}
	}
	return out, soon, nil
}

// trustedOnly takes out of titles, for a profile with an age limit
// (Access.TrustedOnly), what paired servers the operator doesn't trust
// hold: their copies, and their episodes from a series' or a season's
// count (decided 2026-11-29).
func trustedOnly(ctx context.Context, st *store.Store, titles []*store.TitleInfo) error {
	return TrustedOnly(ctx, st, titles)
}

// TrustedOnly narrows titles to what a profile with an age limit gets from
// paired servers: those the operator trusts (their copies, and their
// episodes in a series' or a season's count).
func TrustedOnly(ctx context.Context, st *store.Store, titles []*store.TitleInfo) error {
	untrusted, err := st.UntrustedPeers(ctx)
	if err != nil || len(untrusted) == 0 {
		return err
	}
	var refs []store.TitleRef
	for _, t := range titles {
		var kept []string
		for _, id := range t.Peers {
			if !untrusted[id] {
				kept = append(kept, id)
			}
		}
		t.Peers = kept
		if t.Ref.Kind == "series" || t.Ref.Kind == "season" {
			refs = append(refs, t.Ref)
		}
	}
	counts, err := st.TrustedEpisodes(ctx, refs)
	if err != nil {
		return err
	}
	for _, t := range titles {
		if n, ok := counts[t.Ref.Key()]; ok {
			t.Have = n
		}
	}
	return nil
}
