package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
	"github.com/overfin/server/internal/wishes"
)

// The wishes, for the app that fetches them (Overtide): the titles people
// wished for, in the order Overfin's turns give (internal/wishes), never
// who wished them or how many did (SECURITY.md rule 85). The app says back
// what became of each title; a search spends the turn of every account
// that wished for it.

// appWishesLimit is how many titles one read gives at most.
const appWishesLimit = 200

type appWishJSON struct {
	// Kind is movie or season: a series is wished for season by season.
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	TMDB   string `json:"tmdbId"`
	TVDB   string `json:"tvdbId,omitempty"`
	Season *int   `json:"season,omitempty"`
	// Categories are the operator's categories it fits (their IDs), so the
	// app adds it where the operator wants that kind of title.
	Categories []string `json:"categories,omitempty"`
}

// toOvertide reports whether wishes go to an app (Overtide): with Seerr,
// Overfin hands them over itself, and with none, there are none.
func (p *Panel) toOvertide() bool {
	return p.Features.Features().Wishes.To == config.WishesToOvertide
}

// wishesToOvertide notes that wishes go to Overtide: just switched from
// Seerr, the wishes Seerr left are waiting again, for Overtide to take. It
// answers the failure itself.
func (p *Panel) wishesToOvertide(w http.ResponseWriter, r *http.Request) bool {
	if _, err := p.Store.WishesGoTo(r.Context(), config.WishesToOvertide); err != nil {
		p.fail(w, "reading where wishes went", err)
		return false
	}
	return true
}

// activeWishes are the wishes turns are taken among: of profiles whose
// wishing is on, that they may see now.
func (p *Panel) activeWishes(ctx context.Context) ([]store.Wish, error) {
	all, err := p.Store.AllWishes(ctx)
	if err != nil || p.VisibleWishes == nil {
		return all, err
	}
	return p.VisibleWishes(ctx, all)
}

// order reads the turns: the titles to fetch, next first.
func (p *Panel) wishOrder(r *http.Request, limit int) ([]wishes.Next, error) {
	ctx := r.Context()
	all, err := p.activeWishes(ctx)
	if err != nil {
		return nil, err
	}
	states, err := p.Store.WishStates(ctx)
	if err != nil {
		return nil, err
	}
	turns, err := p.Store.WishTurns(ctx)
	if err != nil {
		return nil, err
	}
	return wishes.Order(all, states, turns, p.clock(), limit), nil
}

// appWishes (GET /apps/v1/wishes?limit=N) lists the titles to fetch, next
// first: what can be tried now, waiting for nothing else.
func (p *Panel) appWishes(w http.ResponseWriter, r *http.Request) {
	if p.appKey(w, r, "wishes") == nil {
		return
	}
	limit := appWishesLimit
	for name := range r.URL.Query() {
		if name != "limit" {
			invalid(w, "unknown parameter: "+name)
			return
		}
	}
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > appWishesLimit {
			invalid(w, "limit: 1 to "+strconv.Itoa(appWishesLimit))
			return
		}
		limit = n
	}
	out := []appWishJSON{}
	if p.toOvertide() {
		if !p.wishesToOvertide(w, r) {
			return
		}
		order, err := p.wishOrder(r, limit)
		if err != nil {
			p.fail(w, "reading the wishes", err)
			return
		}
		keys := make([]string, len(order))
		read := []string{}
		for i, n := range order {
			keys[i] = n.Title
			read = append(read, n.Title)
			// A season's TheTVDB ID is its series'.
			if ref, ok := store.ParseTitleKey(n.Title); ok && ref.Kind == "season" {
				read = append(read, ref.Series().Key())
			}
		}
		infos, err := p.Store.TitleInfos(r.Context(), read, tmdb.Day(p.clock()), "")
		if err != nil {
			p.fail(w, "reading the wished titles", err)
			return
		}
		// Categories by film or series ("movie/N", "series/N").
		top := func(ref store.TitleRef) string {
			if ref.Kind == "movie" {
				return "movie/" + ref.TMDB()
			}
			return "series/" + ref.TMDB()
		}
		var tops []string
		for _, key := range keys {
			if ref, ok := store.ParseTitleKey(key); ok {
				tops = append(tops, top(ref))
			}
		}
		categories, err := p.Store.TitleCategories(r.Context(), tops)
		if err != nil {
			p.fail(w, "reading the wished titles' categories", err)
			return
		}
		for _, key := range keys {
			ref, ok := store.ParseTitleKey(key)
			if !ok {
				continue
			}
			j := appWishJSON{Kind: ref.Kind, TMDB: ref.TMDB(), Categories: categories[top(ref)]}
			if ref.Kind == "season" {
				j.Season = &ref.Season
			}
			if t := infos[key]; t != nil {
				j.Name = t.Name
			}
			// A season goes by its series: its name and TheTVDB ID.
			if ref.Kind == "season" {
				if t := infos[ref.Series().Key()]; t != nil {
					j.Name, j.TVDB = t.Name, t.Details.TVDB
				}
			}
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"titles": out, "generatedAt": p.clock().UTC().Format(time.RFC3339)})
}

// appWishMaxWait is the furthest an app can put a wish's next try.
const appWishMaxWait = 90 * 24 * time.Hour

// appWishStatus (POST /apps/v1/wishes/status) is the app saying what became
// of a wished title: downloading, notFound (with nextTry, when it tries
// again), unreleased (with releaseDate, if known) or waiting (it gave up on
// it for now). A search, found or not, spends the turn of every account
// that wished for it; waiting for a release spends nothing.
func (p *Panel) appWishStatus(w http.ResponseWriter, r *http.Request) {
	if p.appKey(w, r, "wishes") == nil {
		return
	}
	// Wishes going to Seerr are followed there: an app has none to report.
	if !p.toOvertide() {
		notFound(w, "Wishes don't go to an app")
		return
	}
	if !p.wishesToOvertide(w, r) {
		return
	}
	var req struct {
		Kind        string `json:"kind"`
		TMDB        string `json:"tmdbId"`
		Season      *int   `json:"season"`
		State       string `json:"state"`
		NextTry     string `json:"nextTry"`
		ReleaseDate string `json:"releaseDate"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		invalid(w, "not a wish's status")
		return
	}
	n, err := strconv.Atoi(req.TMDB)
	if err != nil || n < 1 || strconv.Itoa(n) != req.TMDB {
		invalid(w, "tmdbId: a TMDB ID")
		return
	}
	var key string
	switch {
	case req.Kind == "movie" && req.Season == nil:
		key = "movie/tmdb/" + req.TMDB
	case req.Kind == "season" && req.Season != nil && *req.Season >= 0 && *req.Season <= 9999:
		key = "series/tmdb/" + req.TMDB + "/s" + strconv.Itoa(*req.Season)
	default:
		invalid(w, "kind: movie, or season with its number")
		return
	}
	st := store.WishState{Title: key}
	spends := false
	switch req.State {
	case "downloading":
		st.State, spends = store.WishDownloading, true
	case "notFound":
		st.State, spends = store.WishNotFound, true
		if req.NextTry != "" {
			at, err := time.Parse(time.RFC3339, req.NextTry)
			if err != nil {
				invalid(w, "nextTry: an RFC 3339 time")
				return
			}
			// Within three months: a wish is never parked for good.
			if latest := p.clock().Add(appWishMaxWait); at.After(latest) {
				at = latest
			}
			st.NextTry = at
		}
	case "unreleased":
		st.State = store.WishUnreleased
		if req.ReleaseDate != "" {
			if _, err := time.Parse(time.DateOnly, req.ReleaseDate); err != nil {
				invalid(w, "releaseDate: YYYY-MM-DD")
				return
			}
			st.ReleaseOn = req.ReleaseDate
		}
	case "waiting":
	default:
		invalid(w, "state: downloading, notFound, unreleased or waiting")
		return
	}
	ctx := r.Context()
	// Only a title someone's wish offers now: not one wished only by
	// profiles whose wishing is off, or that can't see it any more, so
	// the answer says nothing of those wishes and changes nothing.
	active, err := p.activeWishes(ctx)
	if err != nil {
		p.fail(w, "reading the wishes", err)
		return
	}
	found := false
	for _, wi := range active {
		if wi.Title == key {
			found = true
			break
		}
	}
	if !found {
		notFound(w, "No one wishes for this title")
		return
	}
	// A search spends a turn only for a title that was due (in line), so a
	// state told again spends nothing: then every account that wished for
	// it spends its turn, since each gets it.
	if spends {
		order, err := p.wishOrder(r, store.MaxWishes)
		if err != nil {
			p.fail(w, "reading the wishes", err)
			return
		}
		for _, next := range order {
			if next.Title == key {
				if _, err := p.Store.SpendWishTurns(ctx, key, store.WishTurnOf{AccountID: next.AccountID, ProfileID: next.ProfileID}); err != nil {
					p.fail(w, "spending the turns", err)
					return
				}
				break
			}
		}
	}
	if err := p.Store.SetWishState(ctx, st); err != nil {
		p.fail(w, "keeping a wish's state", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
