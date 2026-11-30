package api

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// Titles, whether a library has them or not (milestone 5): a film, a
// series, a season or an episode has one ID, one shape and one page, and
// everything about it comes from TMDB's data, never Jellyfin's. A library's
// copies of a title only decide whether it can be played.

// titleID is a title's ID in the API: its key, with underscores
// (movie/tmdb/949 → title_movie_tmdb_949). No part of a key has one.
func titleID(key string) string { return library.TitlePrefix + strings.ReplaceAll(key, "/", "_") }

// titleRef checks a title's ID. Only a title's one ID is taken: not
// "_s01" for "_s1", nor "_0949" for TMDB's 949, which would be kept, and
// fetched from TMDB again, as another title.
// episodeAlone is an episode's ID by TMDB's ID of it alone, which only
// GET /titles/{id} takes: title_episode_tmdb_1158146.
var episodeAlone = regexp.MustCompile(`^title_episode_tmdb_([1-9][0-9]{0,9})$`)

func titleRef(id string) (store.TitleRef, bool) {
	rest, ok := strings.CutPrefix(id, library.TitlePrefix)
	if !ok || len(rest) > 120 {
		return store.TitleRef{}, false
	}
	ref, ok := store.ParseTitleKey(strings.ReplaceAll(rest, "_", "/"))
	if !ok || titleID(ref.Key()) != id {
		return store.TitleRef{}, false
	}
	if t := ref.TMDB(); t != "" {
		if n, err := strconv.Atoi(t); err != nil || strconv.Itoa(n) != t || !tmdb.ValidID(n) {
			return store.TitleRef{}, false
		}
	}
	return ref, true
}

type titleCast struct {
	// ID is the person's, for their page; absent when unknown.
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name"`
	Character string            `json:"character,omitempty"`
	Image     *library.ImageRef `json:"image,omitempty"`
}

// titleDetail is a title's page: a series' with its seasons, a season's
// with its episodes.
type titleDetail struct {
	library.TitleSummary
	Overview string                 `json:"overview,omitempty"`
	Tagline  string                 `json:"tagline,omitempty"`
	Genres   []string               `json:"genres,omitempty"`
	Cast     []titleCast            `json:"cast,omitempty"`
	Seasons  []library.TitleSummary `json:"seasons,omitempty"`
	Episodes []episodeJSON          `json:"episodes,omitempty"`
	// Collection is the collection a film belongs to, when the profile
	// sees it (collections.go).
	Collection *collectionRef `json:"collection,omitempty"`
	// NotInterested says the profile said it isn't interested in this film
	// or series: its recommendations leave it out.
	NotInterested bool `json:"notInterested,omitempty"`
	// Crew are who directed and wrote an episode (Character holds
	// "Director" or "Writer"); its guest stars are in Cast.
	Crew []titleCast `json:"crew,omitempty"`
	// Copies are a film's or an episode's copies the profile may see,
	// MSFP's copy objects as they are, in Overfin's order (copies.go);
	// Limits, Wishes and Encoders, Overfin's wrapper for a play of them.
	Copies []wire.Copy `json:"copies,omitempty"`
	// Peers are the IDs of the copies paired servers hold (Overfin's
	// wrapper): the player prefers this server's own (D11).
	Peers    []string        `json:"peers,omitempty"`
	Limits   *playLimitsJSON `json:"limits,omitempty"`
	Wishes   *wishesJSON     `json:"wishes,omitempty"`
	Encoders *encodersJSON   `json:"encoders,omitempty"`
	// Sources are where a film or an episode plays from for the profile,
	// in the order playing picks them (the first is Play's): this server
	// and the paired servers holding it, each once (availability.go).
	// ShowAvailability is the control panel's setting: off, the page
	// doesn't list them, and only the first is given, nameless.
	Sources          []sourceJSON `json:"sources,omitempty"`
	ShowAvailability bool         `json:"showAvailability"`
	// Rank is a film's or a series' place on the server by its value,
	// among the titles of its kind the profile may see (1 the most
	// valued); absent when it has none.
	Rank *int `json:"rank,omitempty"`
}

// collectionRef names a collection.
type collectionRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// episodeJSON is an episode in its season's list: with what it's about.
type episodeJSON struct {
	library.TitleSummary
	Overview string `json:"overview,omitempty"`
	// EpisodeEnd is the last episode a file holding several holds, on its
	// first's row (the others' rows go); Parts, each episode's title and
	// overview, in order.
	EpisodeEnd int           `json:"episodeEnd,omitempty"`
	Parts      []episodePart `json:"parts,omitempty"`
}

// episodePart is one episode of a file holding several.
type episodePart struct {
	Name     string `json:"name"`
	Overview string `json:"overview,omitempty"`
}

// mergeShared folds the episodes held by the same file as an earlier one
// into its row (shared: by key, the file's first episode's key): one row,
// "Episodes 1–2", the titles joined, each overview under its title, the
// lengths added up. rowID is the ID of a key's row: a key by numbers is
// shown by its episode's ID once TMDB's is known.
func mergeShared(rows []episodeJSON, keys []string, shared map[string]string, rowID func(key string) string) []episodeJSON {
	if len(shared) == 0 {
		return rows
	}
	at := map[string]int{}
	for i, r := range rows {
		at[r.ID] = i
	}
	gone := map[int]bool{}
	for _, key := range keys {
		first, ok := shared[key]
		if !ok {
			continue
		}
		i, okRow := at[rowID(key)]
		f, okFirst := at[rowID(first)]
		ref, okRef := store.ParseTitleKey(key)
		if !okRow || !okFirst || !okRef || i == f {
			continue
		}
		row := &rows[f]
		if row.Parts == nil {
			row.Parts = []episodePart{{Name: row.Name, Overview: row.Overview}}
		}
		row.Parts = append(row.Parts, episodePart{Name: rows[i].Name, Overview: rows[i].Overview})
		switch {
		case row.Name == "":
			row.Name = rows[i].Name
		case rows[i].Name != "":
			row.Name += " / " + rows[i].Name
		}
		// The file's length is all of its episodes'; TMDB's runtimes add up.
		if !row.FromFile {
			row.DurationMs += rows[i].DurationMs
		}
		row.EpisodeEnd = max(row.EpisodeEnd, ref.Episode)
		gone[i] = true
	}
	out := rows[:0:0]
	for i, r := range rows {
		if !gone[i] {
			out = append(out, r)
		}
	}
	return out
}

// today is the day titles are read for (what has aired, what is out).
func today() string { return tmdb.Day(time.Now()) }

// availability is whether a library has a title: all of it, part of it
// (a series or a season), or none. A specials season is never part there:
// specials are extras (making-ofs, recaps), what a library has of them is
// all it has.
func availability(t *store.TitleInfo) string {
	switch t.Ref.Kind {
	case "series", "season":
		switch {
		case t.Have == 0:
			return "missing"
		case t.Have >= t.Aired || (t.Ref.Kind == "season" && t.Ref.Season == 0):
			return "available"
		}
		return "partiallyAvailable"
	}
	if len(t.Items) > 0 || len(t.Peers) > 0 {
		return "available"
	}
	return "missing"
}

func summaryOf(t *store.TitleInfo) library.TitleSummary {
	s := library.TitleSummary{ID: titleID(t.Ref.Key()), Kind: t.Ref.Kind, Name: t.Name, Year: t.Year, AirDate: t.AirDate,
		DurationMs: int64(t.Details.Runtime) * 60_000, Availability: availability(t), Certification: t.Certification, Age: t.Age}
	if s.Kind == "item" {
		s.Kind = "other"
		if t.ItemKind == "movie" || t.ItemKind == "episode" {
			s.Kind = t.ItemKind
		}
	}
	s.Playable = ((t.Ref.Kind == "movie" || t.Ref.Kind == "episode") && len(t.Items)+len(t.Peers) > 0) ||
		(t.Ref.Kind == "item" && len(t.Items) > 0)
	if t.Ref.Kind == "season" || t.Ref.Kind == "episode" {
		s.Series = &library.TitleParent{ID: titleID(t.Ref.Series().Key()), Name: t.SeriesName}
		n := t.Ref.Season
		s.SeasonNumber = &n
	}
	if t.Ref.Kind == "episode" {
		n := t.Ref.Episode
		s.EpisodeNumber = &n
		s.Season = &library.TitleParent{ID: titleID(t.Ref.SeasonOf().Key()), Name: t.SeasonName}
	}
	if t.Ref.Kind == "series" || t.Ref.Kind == "season" {
		s.EpisodeCount = &library.EpisodeCount{InLibrary: t.Have, Aired: t.Aired}
	}
	if t.Score > 0 && (t.Ref.Kind == "movie" || t.Ref.Kind == "series" || t.Ref.Kind == "episode") {
		s.Ratings = []library.Rating{{Source: "tmdb", Value: math.Round(t.Score*10) / 10, Votes: t.Votes}}
	}
	ref := func(typ, path string, aspect *float64) *library.ImageRef {
		if id := imageID(typ, path); id != "" {
			return &library.ImageRef{URL: "/api/v1/images/" + id, AspectRatio: aspect}
		}
		return nil
	}
	im := library.Images{Logo: ref("logo", t.Logo, nil)}
	if t.Ref.Kind == "episode" || t.ItemKind == "episode" {
		// An episode's picture is its still, else a frame of its video.
		im.Primary = ref("still", t.Still, &wideAspect)
		if im.Primary == nil && t.Frame != "" {
			im.Primary = &library.ImageRef{URL: "/api/v1/images/" + frameImage + t.Frame, AspectRatio: &wideAspect}
		}
		im.Thumb = im.Primary
	} else {
		im.Primary = ref("poster", t.Poster, &posterAspect)
	}
	if t.Ref.Kind == "movie" || t.Ref.Kind == "series" {
		im.Textless = ref("poster", t.Textless, &posterAspect)
	}
	if r := ref("backdrop", t.Backdrop, &wideAspect); r != nil {
		im.Backdrops = []library.ImageRef{*r}
	}
	if im.Primary != nil || im.Logo != nil || im.Backdrops != nil {
		s.Images = &im
	}
	return s
}

// visibleTitles says, for each title, whether the profile may see it: one
// a library has, when it may see one of its copies (libraries, hidden
// tags, kids limits); one no library has, never for a profile limited to
// some libraries (rule 42) or in a genre the panel leaves out, else when
// it's out as the panel asks (titles shown) and, for a kids profile, rated
// within its limits. One a paired server holds for us is judged as one no
// library has, but counts as out; for a profile with an age limit, only a
// server the operator trusts counts (trustedOnly). A file no one
// identified, only through its copies. Specials neither a library nor a paired server has, and
// seasons without a single episode, never show.
func (l Library) visibleTitles(ctx context.Context, p *store.Profile, titles []*store.TitleInfo) ([]bool, error) {
	visible, _, err := l.visibility(ctx, p, titles, false)
	return visible, err
}

// visibility is visibleTitles; with upcoming, a film or a series no
// library has that isn't out yet as the panel asks (its release known) is
// visible too, and marked in soon: a collection's page shows those, to be
// requested once they're out.
func (l Library) visibility(ctx context.Context, p *store.Profile, titles []*store.TitleInfo, upcoming bool) (out, soon []bool, err error) {
	out = make([]bool, len(titles))
	soon = make([]bool, len(titles))
	a, err := l.access(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if a.TrustedOnly() && !a.Limited() {
		if err := l.trustedOnly(ctx, titles); err != nil {
			return nil, nil, err
		}
	}
	var copies []string
	for _, t := range titles {
		copies = append(copies, t.Items...)
	}
	var allowed map[string]bool
	if a != nil && len(copies) > 0 {
		if allowed, _, err = l.Provisioner.Store.AllowedItems(ctx, *a, copies); err != nil {
			return nil, nil, err
		}
	}
	st := l.Provisioner.Store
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
		if (len(t.Items) == 0 || len(t.Peers) > 0) && t.Ref.TMDB() != "" {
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
		if shown != "all" {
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
	day := today()
	for i, t := range titles {
		k := key(t)
		part := t.Ref.Kind == "season" || t.Ref.Kind == "episode"
		// Held for us by a paired server (ROADMAP.md milestone 6): judged
		// as a title no library has, but out already.
		held := len(t.Peers) > 0
		if len(t.Items) > 0 {
			out[i] = a == nil
			for _, id := range t.Items {
				out[i] = out[i] || allowed[id]
			}
			if out[i] || !held {
				continue
			}
		}
		switch {
		case a.Limited():
			continue // limited to some libraries or categories: only what they have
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
func (l Library) trustedOnly(ctx context.Context, titles []*store.TitleInfo) error {
	st := l.Provisioner.Store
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

// titleSummaries returns titles by key, in order, each once, leaving out
// those the profile may not see, with what it did with them.
func (l Library) titleSummaries(ctx context.Context, p *store.Profile, keys []string) ([]library.TitleSummary, error) {
	return l.summaries(ctx, p, keys, false)
}

// summaries is titleSummaries; with upcoming, the films and series no
// library has that aren't out yet are listed too, marked (visibility).
func (l Library) summaries(ctx context.Context, p *store.Profile, keys []string, upcoming bool) ([]library.TitleSummary, error) {
	st := l.Provisioner.Store
	infos, err := st.TitleInfos(ctx, keys, today(), p.TextLanguage)
	l.wantTexts(p, infos)
	if err != nil {
		return nil, err
	}
	var list []*store.TitleInfo
	seen := map[string]bool{}
	for _, k := range keys {
		if t := infos[k]; t != nil && !seen[k] {
			seen[k] = true
			list = append(list, t)
		}
	}
	visible, soon, err := l.visibility(ctx, p, list, upcoming)
	if err != nil {
		return nil, err
	}
	var shown []string
	for i, t := range list {
		if visible[i] {
			shown = append(shown, t.Ref.Key())
		}
	}
	states, err := st.PersonalStates(ctx, p.ID, shown)
	if err != nil {
		return nil, err
	}
	// A film's or an episode's real length, from its file, when the
	// libraries have it: TMDB's runtime is what it's said to last.
	var items []string
	for i, t := range list {
		if visible[i] && (t.Ref.Kind == "movie" || t.Ref.Kind == "episode") && len(t.Items) > 0 {
			items = append(items, t.Items[0])
		}
	}
	lengths, err := st.FileDurations(ctx, items)
	if err != nil {
		return nil, err
	}
	out := []library.TitleSummary{}
	var outKeys []string
	for i, t := range list {
		if !visible[i] {
			continue
		}
		s := summaryOf(t)
		if (t.Ref.Kind == "movie" || t.Ref.Kind == "episode") && len(t.Items) > 0 {
			if ms, ok := lengths[t.Items[0]]; ok {
				s.DurationMs, s.FromFile = ms, true
			}
		}
		if st, ok := states[t.Ref.Key()]; ok {
			s.UserState = stateOf(st)
		}
		s.Upcoming = soon[i]
		out = append(out, s)
		outKeys = append(outKeys, t.Ref.Key())
	}
	l.withLeaving(ctx, p, out, outKeys)
	return out, nil
}

func stateOf(s store.Personal) *library.UserState {
	out := &library.UserState{PositionMs: s.PositionMs, Played: s.Played, PlayCount: s.PlayCount, Favorite: s.Favorite}
	if !s.LastPlayedAt.IsZero() {
		out.LastPlayedAt = s.LastPlayedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// describe makes sure TMDB's data for a title is kept, fetching what's
// missing now: a title no library has, or a season no one browsed yet.
// When TMDB can't answer, what's kept is shown.
//
// Each account asks TMDB at most Lookups' number a minute (a title or a
// season not kept yet): someone asking made-up IDs can't have this server
// flood TMDB. Past it, the page shows what's kept.
func (l Library) describe(ctx context.Context, account string, r store.TitleRef) {
	tmdbID := r.TMDB()
	if l.Titles == nil || tmdbID == "" {
		return
	}
	asks := func() bool { return l.Lookups == nil || l.Lookups.allow(account, time.Now()) }
	st := l.Provisioner.Store
	kind := r.Kind
	if kind != "movie" {
		kind = "series"
	}
	t, err := st.TitleByTMDB(ctx, kind, tmdbID)
	if err == nil && (t == nil || len(t.Details) == 0) {
		if !asks() {
			return
		}
		err = l.Titles.FetchTitle(ctx, kind, tmdbID)
	}
	// An episode by ID is of a season kept already.
	if err == nil && (r.Kind == "season" || (r.Kind == "episode" && r.EpisodeID == 0)) {
		var se *store.Season
		if se, err = st.SeasonByTMDB(ctx, tmdbID, r.Season); err == nil && se == nil {
			if !asks() {
				return
			}
			err = l.Titles.FetchSeason(ctx, tmdbID, r.Season)
		}
	}
	if err != nil && !errors.Is(err, tmdb.ErrNotFound) && ctx.Err() == nil {
		l.Logger.Warn("describing a title from TMDB failed", "title", r.Key(), "err", err)
	}
}

// textless makes sure a film's or a series' text-free poster was asked of
// TMDB, asking it now when it never was; when TMDB can't answer, the page
// shows without it.
func (l Library) textless(ctx context.Context, r store.TitleRef) {
	if l.Titles == nil || r.TMDB() == "" || (r.Kind != "movie" && r.Kind != "series") {
		return
	}
	err := l.Titles.FetchTextless(ctx, store.ArtworkTarget{Kind: r.Kind, TMDB: r.TMDB()})
	if err != nil && ctx.Err() == nil {
		l.Logger.Warn("asking TMDB a title's text-free poster failed", "title", r.Key(), "err", err)
	}
}

// title serves a title's page: a series with its seasons, a season with
// its episodes, in a library or not.
func (l Library) title(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	// An episode by TMDB's ID of it alone (the player's address), answered
	// with its whole ID.
	if m := episodeAlone.FindStringSubmatch(id); m != nil {
		n, _ := strconv.Atoi(m[1])
		series, err := l.Provisioner.Store.EpisodeSeries(ctx, n)
		if err != nil {
			l.storeError(w, err)
			return
		}
		id = library.TitlePrefix + "series_tmdb_" + series + "_e" + m[1]
	}
	ref, ok := titleRef(id)
	if !ok {
		problem.Send(w, problem.NotFound, "")
		return
	}
	l.describe(ctx, p.AccountID, ref)
	l.textless(ctx, ref)
	st := l.Provisioner.Store
	key := ref.Key()
	infos, err := st.TitleInfos(ctx, []string{key}, today(), p.TextLanguage)
	l.wantTexts(p, infos)
	if err != nil {
		l.storeError(w, err)
		return
	}
	t := infos[key]
	if t == nil || (!t.Known && len(t.Items) == 0) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	sums, err := l.titleSummaries(ctx, p, []string{key})
	if err != nil {
		l.storeError(w, err)
		return
	}
	if len(sums) == 0 {
		problem.Send(w, problem.NotFound, "")
		return
	}
	out := titleDetail{TitleSummary: sums[0], Overview: t.Overview, Tagline: t.Details.Tagline, Genres: t.Details.Genres}
	if out.Rank, err = l.rankFor(ctx, p, key); err != nil {
		l.storeError(w, err)
		return
	}
	if ref.Kind == "movie" || ref.Kind == "series" {
		if out.NotInterested, err = st.IsNotInterested(ctx, p.ID, key); err != nil {
			l.storeError(w, err)
			return
		}
	}
	for _, c := range t.Crew {
		tc := titleCast{Name: c.Name, Character: c.Character}
		if c.TMDB != "" {
			tc.ID = personID(c.TMDB)
		}
		if id := images.ArtworkID("profile", c.Profile); id != "" {
			tc.Image = &library.ImageRef{URL: "/api/v1/images/" + id}
		}
		out.Crew = append(out.Crew, tc)
	}
	if ref.Kind == "movie" || ref.Kind == "episode" {
		if err := l.copiesPage(ctx, p, t, &out); err != nil {
			l.storeError(w, err)
			return
		}
		if out.Sources, out.ShowAvailability, err = l.availability(ctx, p, id, ref); err != nil {
			l.storeError(w, err)
			return
		}
	}
	for _, c := range t.Details.Cast {
		tc := titleCast{Name: c.Name, Character: c.Character}
		if c.TMDB != "" {
			tc.ID = personID(c.TMDB)
		}
		if id := images.ArtworkID("profile", c.Profile); id != "" {
			tc.Image = &library.ImageRef{URL: "/api/v1/images/" + id}
		}
		out.Cast = append(out.Cast, tc)
	}
	if ref.Kind == "movie" && ref.TMDB() != "" {
		c, err := st.FilmCollection(ctx, ref.TMDB())
		shown := false
		if err == nil && c != nil {
			shown, err = l.collectionShown(ctx, p, c.ID)
		}
		if err != nil {
			l.storeError(w, err)
			return
		}
		if shown {
			out.Collection = &collectionRef{ID: collectionID(c.ID), Name: c.Name}
		}
	}
	switch ref.Kind {
	case "series":
		numbers, err := st.SeriesSeasons(ctx, ref, t.Details.Seasons, store.AccessOf(p).TrustedOnly())
		if err != nil {
			l.storeError(w, err)
			return
		}
		// Specials last.
		var keys []string
		for _, n := range numbers {
			if n > 0 {
				keys = append(keys, store.TitleRef{Kind: "season", Source: ref.Source, ID: ref.ID, Season: n}.Key())
			}
		}
		if len(numbers) > 0 && numbers[0] == 0 {
			keys = append(keys, store.TitleRef{Kind: "season", Source: ref.Source, ID: ref.ID, Season: 0}.Key())
		}
		if out.Seasons, err = l.titleSummaries(ctx, p, keys); err != nil {
			l.storeError(w, err)
			return
		}
	case "season":
		numbers, err := st.SeasonEpisodes(ctx, ref, store.AccessOf(p).TrustedOnly())
		if err != nil {
			l.storeError(w, err)
			return
		}
		var keys []string
		for _, n := range numbers {
			keys = append(keys, store.TitleRef{Kind: "episode", Source: ref.Source, ID: ref.ID, Season: ref.Season, Episode: n}.Key())
		}
		episodes, err := l.titleSummaries(ctx, p, keys)
		if err != nil {
			l.storeError(w, err)
			return
		}
		infos, err := st.TitleInfos(ctx, keys, today(), p.TextLanguage)
		l.wantTexts(p, infos)
		if err != nil {
			l.storeError(w, err)
			return
		}
		overviews := map[string]string{}
		for _, t := range infos {
			overviews[titleID(t.Ref.Key())] = t.Overview
		}
		for _, e := range episodes {
			out.Episodes = append(out.Episodes, episodeJSON{TitleSummary: e, Overview: overviews[e.ID]})
		}
		// A file holding several episodes: one row for them.
		shared, err := st.SharedFiles(ctx, keys)
		if err != nil {
			l.storeError(w, err)
			return
		}
		out.Episodes = mergeShared(out.Episodes, keys, shared, func(key string) string {
			if t := infos[key]; t != nil {
				return titleID(t.Ref.Key())
			}
			return titleID(key)
		})
	}
	writeOK(w, out)
}

// visibleTitle reads the title the request's path names, when the profile
// may see it, or writes "not found".
func (l Library) visibleTitle(w http.ResponseWriter, r *http.Request, p *store.Profile) (*store.TitleInfo, bool) {
	ref, ok := titleRef(r.PathValue("id"))
	if !ok {
		problem.Send(w, problem.NotFound, "")
		return nil, false
	}
	return l.visibleTitleRef(w, r.Context(), p, ref)
}

// visibleTitleRef reads a title the profile may see, or writes "not
// found".
func (l Library) visibleTitleRef(w http.ResponseWriter, ctx context.Context, p *store.Profile, ref store.TitleRef) (*store.TitleInfo, bool) {
	key := ref.Key()
	infos, err := l.Provisioner.Store.TitleInfos(ctx, []string{key}, today(), p.TextLanguage)
	l.wantTexts(p, infos)
	if err != nil {
		l.storeError(w, err)
		return nil, false
	}
	t := infos[key]
	if t == nil || (!t.Known && len(t.Items) == 0) {
		problem.Send(w, problem.NotFound, "")
		return nil, false
	}
	visible, err := l.visibleTitles(ctx, p, []*store.TitleInfo{t})
	if err != nil {
		l.storeError(w, err)
		return nil, false
	}
	if !visible[0] {
		problem.Send(w, problem.NotFound, "")
		return nil, false
	}
	return t, true
}

func (l Library) markTitlePlayed(w http.ResponseWriter, r *http.Request) {
	l.markTitle(w, r, true, false)
}
func (l Library) unmarkTitlePlayed(w http.ResponseWriter, r *http.Request) {
	l.markTitle(w, r, false, false)
}
func (l Library) markTitleFavorite(w http.ResponseWriter, r *http.Request) {
	l.markTitle(w, r, true, true)
}
func (l Library) unmarkTitleFavorite(w http.ResponseWriter, r *http.Request) {
	l.markTitle(w, r, false, true)
}

// markTitle marks a title watched or a favorite, or not. A series or a
// season marked watched (or not) marks its aired episodes too, those no
// library has included.
func (l Library) markTitle(w http.ResponseWriter, r *http.Request, on, favorite bool) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	t, ok := l.visibleTitle(w, r, p)
	if !ok {
		return
	}
	// Favorites are films and series: the Favorites page lists nothing
	// else. Taking one off an episode still works, for those made before.
	if favorite && on && t.Ref.Kind == "episode" {
		problem.Send(w, problem.InvalidRequest, "an episode can't be a favorite")
		return
	}
	ctx := r.Context()
	st := l.Provisioner.Store
	key := t.Ref.Key()
	now := time.Now()
	var err error
	if favorite {
		err = st.SetFavorite(ctx, p.ID, key, first(t.Items), on, now)
	} else {
		item := first(t.Items)
		if t.Ref.Kind == "episode" && item != "" {
			item = st.RealItem(ctx, item) // a later episode's row isn't a Jellyfin item: its file is
		}
		titles := map[string]string{key: item}
		episodes, eerr := l.episodesOf(ctx, t)
		if eerr != nil {
			l.storeError(w, eerr)
			return
		}
		for _, e := range episodes {
			titles[e.Ref.Key()] = first(e.Items)
		}
		// An episode of a file holding several: the file's other episodes
		// with it, as watching it to the end marks them.
		// The file's first episode is the file's own item; RangeKeys only
		// lists the episodes after it.
		if t.Ref.Kind == "episode" {
			for _, item := range t.Items {
				real := st.RealItem(ctx, item)
				own, kerr := st.TitleKeys(ctx, []string{real})
				if kerr != nil {
					l.storeError(w, kerr)
					return
				}
				more, rerr := st.RangeKeys(ctx, real)
				if rerr != nil {
					l.storeError(w, rerr)
					return
				}
				if k := own[real]; k != "" && !strings.HasPrefix(k, "item/") {
					if _, ok := titles[k]; !ok {
						titles[k] = real
					}
				}
				for _, k := range more {
					if _, ok := titles[k]; !ok {
						titles[k] = ""
					}
				}
			}
		}
		err = st.SetPlayed(ctx, p.ID, titles, on, now)
	}
	if err != nil {
		l.storeError(w, err)
		return
	}
	state, err := l.userState(ctx, p, key)
	if err != nil {
		l.storeError(w, err)
		return
	}
	writeOK(w, state)
}

// episodesOf lists a series' or a season's aired episodes (and any a
// library has), as titles; nothing for other titles.
func (l Library) episodesOf(ctx context.Context, t *store.TitleInfo) ([]*store.TitleInfo, error) {
	st := l.Provisioner.Store
	var seasons []int
	switch t.Ref.Kind {
	case "series":
		var err error
		// Every paired server's seasons: a watched mark goes on every
		// episode, whoever may see it.
		if seasons, err = st.SeriesSeasons(ctx, t.Ref, t.Details.Seasons, false); err != nil {
			return nil, err
		}
	case "season":
		seasons = []int{t.Ref.Season}
	default:
		return nil, nil
	}
	var keys []string
	for _, n := range seasons {
		season := store.TitleRef{Kind: "season", Source: t.Ref.Source, ID: t.Ref.ID, Season: n}
		numbers, err := st.SeasonEpisodes(ctx, season, false)
		if err != nil {
			return nil, err
		}
		for _, e := range numbers {
			keys = append(keys, store.TitleRef{Kind: "episode", Source: t.Ref.Source, ID: t.Ref.ID, Season: n, Episode: e}.Key())
		}
	}
	day := today()
	infos, err := st.TitleInfos(ctx, keys, day, "")
	if err != nil {
		return nil, err
	}
	var out []*store.TitleInfo
	for _, k := range keys {
		e := infos[k]
		if e != nil && (len(e.Items) > 0 || (e.AirDate != "" && e.AirDate <= day)) {
			out = append(out, e)
		}
	}
	return out, nil
}

// forgetTitleProgress takes a title out of Continue Watching.
func (l Library) forgetTitleProgress(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	t, ok := l.visibleTitle(w, r, p)
	if !ok {
		return
	}
	ctx := r.Context()
	key := t.Ref.Key()
	if err := l.Provisioner.Store.ForgetProgress(ctx, p.ID, key); err != nil {
		l.storeError(w, err)
		return
	}
	// An episode taken out of Continue Watching takes its series out, its
	// next episode included, until the profile watches it again.
	if t.Ref.Kind == "episode" {
		if err := l.Provisioner.Store.DismissContinue(ctx, p.ID, t.Ref.Series(), time.Now()); err != nil {
			l.storeError(w, err)
			return
		}
	}
	state, err := l.userState(ctx, p, key)
	if err != nil {
		l.storeError(w, err)
		return
	}
	writeOK(w, state)
}

func (l Library) markNotInterested(w http.ResponseWriter, r *http.Request) {
	l.notInterested(w, r, true)
}
func (l Library) unmarkNotInterested(w http.ResponseWriter, r *http.Request) {
	l.notInterested(w, r, false)
}

// notInterested records that the profile isn't interested in a film or a
// series, or takes it back: its recommendations leave the title out, and
// nothing else changes (not its value, nor anything others see).
func (l Library) notInterested(w http.ResponseWriter, r *http.Request, on bool) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	t, ok := l.visibleTitle(w, r, p)
	if !ok {
		return
	}
	if t.Ref.Kind != "movie" && t.Ref.Kind != "series" {
		problem.Send(w, problem.InvalidRequest, "only a film or a series")
		return
	}
	if err := l.Provisioner.Store.SetNotInterested(r.Context(), p.ID, t.Ref.Key(), on, time.Now()); err != nil {
		l.storeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func first(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

// nextEpisode is the episode after ep that the profile may see: the next
// ones of its season, else the first ones of the seasons after it
// (specials only after a special); nil when there's none.
func (l Library) nextEpisode(ctx context.Context, p *store.Profile, ep store.TitleRef) (*library.TitleSummary, error) {
	st := l.Provisioner.Store
	ep, err := st.PlaceTitle(ctx, ep)
	if err != nil {
		return nil, err
	}
	var keys []string
	add := func(season int, after int) error {
		numbers, err := st.SeasonEpisodes(ctx, store.TitleRef{Kind: "season", Source: ep.Source, ID: ep.ID, Season: season}, store.AccessOf(p).TrustedOnly())
		if err != nil {
			return err
		}
		for _, n := range numbers {
			if n > after && len(keys) < 10 {
				keys = append(keys, store.TitleRef{Kind: "episode", Source: ep.Source, ID: ep.ID, Season: season, Episode: n}.Key())
			}
		}
		return nil
	}
	// Not one the same file holds (S01E01-E02: after E01 comes E03, the
	// file having played both): left out before looking further, so a
	// season whose last file holds two goes on to the next season.
	self := ep.Key()
	notSameFile := func() error {
		if len(keys) == 0 {
			return nil
		}
		shared, err := st.SharedFiles(ctx, append([]string{self}, keys...))
		if err != nil {
			return err
		}
		file := cmp.Or(shared[self], self)
		kept := keys[:0]
		for _, k := range keys {
			if shared[k] != file {
				kept = append(kept, k)
			}
		}
		keys = kept
		return nil
	}
	if err := add(ep.Season, ep.Episode); err != nil {
		return nil, err
	}
	if err := notSameFile(); err != nil {
		return nil, err
	}
	if len(keys) == 0 && ep.Season > 0 {
		series := ep.Series()
		infos, err := st.TitleInfos(ctx, []string{series.Key()}, today(), p.TextLanguage)
		l.wantTexts(p, infos)
		if err != nil {
			return nil, err
		}
		var listed []store.SeasonInfo
		if t := infos[series.Key()]; t != nil {
			listed = t.Details.Seasons
		}
		seasons, err := st.SeriesSeasons(ctx, series, listed, store.AccessOf(p).TrustedOnly())
		if err != nil {
			return nil, err
		}
		for _, n := range seasons {
			if n > ep.Season && len(keys) == 0 {
				if err := add(n, -1); err != nil {
					return nil, err
				}
			}
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	// The first the profile may see (one not out yet isn't shown).
	sums, err := l.titleSummaries(ctx, p, keys)
	if err != nil || len(sums) == 0 {
		return nil, err
	}
	return &sums[0], nil
}

// upNext is what playing a series plays for the profile: the episode it's
// in the middle of, and where; else the one after the last it finished;
// else the first. Not found when no library has an episode it may see.
func (l Library) upNext(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	t, ok := l.visibleTitle(w, r, p)
	if !ok {
		return
	}
	if t.Ref.Kind != "series" {
		problem.Send(w, problem.NotFound, "")
		return
	}
	ctx := r.Context()
	a, err := l.access(ctx, p)
	if err != nil {
		l.storeError(w, err)
		return
	}
	key, pos, err := l.Provisioner.Store.SeriesUpNext(ctx, p.ID, t.Ref, a)
	if err != nil {
		l.storeError(w, err)
		return
	}
	var sums []library.TitleSummary
	if key != "" {
		if sums, err = l.titleSummaries(ctx, p, []string{key}); err != nil {
			l.storeError(w, err)
			return
		}
	}
	if len(sums) == 0 || !sums[0].Playable {
		problem.Send(w, problem.NotFound, "")
		return
	}
	writeOK(w, map[string]any{"title": sums[0], "positionMs": pos})
}

// wantTexts asks for the texts infos were shown without, in the profile's
// account's language: they come with a later visit.
func (l Library) wantTexts(p *store.Profile, infos map[string]*store.TitleInfo) {
	var refs []store.TitleRef
	for _, t := range infos {
		if t.Untranslated {
			refs = append(refs, t.Ref)
		}
	}
	if len(refs) > 0 {
		l.Texts.Want(p.TextLanguage, refs)
	}
}
