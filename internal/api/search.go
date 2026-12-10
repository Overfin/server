package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// Search finds titles, in a library or not, and people (POST /search). The
// terms travel in the body, never in a URL (SECURITY.md rule 71), and
// searches are rate-limited per account (rule 48).

type searchPerson struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Department string            `json:"department,omitempty"`
	Image      *library.ImageRef `json:"image,omitempty"`
}

type searchResults struct {
	// Titles are those a library has first, then the others, as TMDB
	// ranks them.
	Titles []library.TitleSummary `json:"titles"`
	People []searchPerson         `json:"people"`
	// PeopleFirst: the search looks like a person's name (TMDB ranked a
	// person first, or someone has that very name, and no library title
	// has it), so people are best shown before titles.
	PeopleFirst bool `json:"peopleFirst,omitempty"`
	// ByID is set when the words were a title's ID, or a link to one
	// (searchid.go): the titles are those it names, and no people.
	ByID *searchByID `json:"byId,omitempty"`
}

// AccountLimiter allows each account a number of actions a minute
// (searches, requests).
type AccountLimiter struct {
	PerMinute int
	mu        sync.Mutex
	recent    map[string][]time.Time
}

// allow says whether an account may act now, and counts it.
func (s *AccountLimiter) allow(account string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recent == nil {
		s.recent = map[string][]time.Time{}
	}
	kept := s.recent[account][:0]
	for _, t := range s.recent[account] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= s.PerMinute {
		s.recent[account] = kept
		return false
	}
	s.recent[account] = append(kept, now)
	// Forget accounts that haven't acted for a minute, now and then.
	if len(s.recent) > 1000 {
		for a, times := range s.recent {
			if len(times) == 0 || now.Sub(times[len(times)-1]) >= time.Minute {
				delete(s.recent, a)
			}
		}
	}
	return true
}

// searchShown is how many of the library's titles a search shows at most.
const searchShown = 30

func (l Library) search(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query string `json:"query"`
	}
	if !decode(r, &body) || utf8.RuneCountInString(body.Query) > 200 {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	caller := l.Sessions.Current(w, r)
	if caller == nil {
		return
	}
	p := caller.Profile
	out := searchResults{Titles: []library.TitleSummary{}, People: []searchPerson{}}
	query := strings.TrimSpace(body.Query)
	if utf8.RuneCountInString(query) < 2 {
		writeOK(w, out)
		return
	}
	if l.Searches != nil && !l.Searches.allow(caller.Account.ID, time.Now()) {
		problem.Send(w, problem.RateLimited, "")
		return
	}
	ctx := r.Context()
	if q, ok := parseID(query); ok {
		l.searchID(w, r, p, q, out)
		return
	}
	a, err := l.access(ctx, p)
	if err != nil {
		l.storeError(w, err)
		return
	}
	// The library's best 30 the profile may see: for one kept from some
	// titles, among more, since its access applies after.
	limit := searchShown
	if !a.Unrestricted() {
		limit = 10 * searchShown
	}
	keys, err := l.Provisioner.Store.SearchLibrary(ctx, query, limit, a.TrustedOnly())
	if err != nil {
		l.storeError(w, err)
		return
	}
	if len(keys) > searchShown {
		// Which it may see: only what visibility looks at, not the
		// summaries' all (the profile's marks, texts asked for).
		infos, err := l.Provisioner.Store.TitleInfos(ctx, keys, today(), "")
		if err != nil {
			l.storeError(w, err)
			return
		}
		var list []*store.TitleInfo
		var at []string
		for _, k := range keys {
			if t := infos[k]; t != nil {
				list, at = append(list, t), append(at, k)
			}
		}
		visible, err := l.visibleTitles(ctx, p, list)
		if err != nil {
			l.storeError(w, err)
			return
		}
		keys = keys[:0]
		for i, k := range at {
			if visible[i] && len(keys) < searchShown {
				keys = append(keys, k)
			}
		}
	}
	if l.Titles != nil {
		titles, people, first, err := l.Titles.Search(ctx, query)
		out.PeopleFirst = first
		if err != nil {
			l.Logger.Warn("searching TMDB failed", "err", err) // the library's results still
		}
		for _, t := range titles {
			keys = append(keys, t.Kind+"/tmdb/"+t.TMDB)
		}
		// The library's titles only (the panel's titles shown): its
		// people only, those in their casts. TMDB's other titles are left
		// out with the rest (catalog.Visibility).
		if people, err = l.libraryPeople(ctx, p, people); err != nil {
			l.storeError(w, err)
			return
		}
		for _, h := range people {
			if store.Fold(h.Name) == store.Fold(query) {
				out.PeopleFirst = true
			}
			sp := searchPerson{ID: personID(h.TMDB), Name: h.Name, Department: h.Department}
			if img := images.ArtworkID("profile", h.Profile); img != "" {
				sp.Image = &library.ImageRef{URL: "/api/v1/images/" + img}
			}
			out.People = append(out.People, sp)
		}
	}
	all, err := l.titleSummaries(ctx, p, keys)
	if err != nil {
		l.storeError(w, err)
		return
	}
	// The library's first, then the others, each in its order.
	for _, t := range all {
		if t.Availability != "missing" {
			out.Titles = append(out.Titles, t)
			if store.Fold(t.Name) == store.Fold(query) {
				out.PeopleFirst = false
			}
		}
	}
	for _, t := range all {
		if t.Availability == "missing" {
			out.Titles = append(out.Titles, t)
		}
	}
	writeOK(w, out)
}

// libraryPeople are those of people a search found that it shows: all of
// them, or while the panel shows the library's titles only, those in the
// cast of one of them the profile may see (rule 41: a person shown says
// the library holds a title with them).
func (l Library) libraryPeople(ctx context.Context, p *store.Profile, people []store.PersonHit) ([]store.PersonHit, error) {
	st := l.Provisioner.Store
	shown, err := st.TitlesShown(ctx)
	if err != nil || shown != "library" || len(people) == 0 {
		return people, err
	}
	ids := make([]string, len(people))
	for i, h := range people {
		ids[i] = h.TMDB
	}
	in, err := st.PeopleInLibrary(ctx, ids, store.AccessOf(p).TrustedOnly())
	if err != nil {
		return nil, err
	}
	a, err := l.access(ctx, p)
	if err != nil {
		return nil, err
	}
	if !a.Unrestricted() {
		var keys []string
		for _, k := range in {
			keys = append(keys, k...)
		}
		infos, err := st.TitleInfos(ctx, keys, today(), p.TextLanguage)
		if err != nil {
			return nil, err
		}
		var list []*store.TitleInfo
		for _, t := range infos {
			list = append(list, t)
		}
		visible, err := l.visibleTitles(ctx, p, list)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for i, t := range list {
			if visible[i] {
				seen[t.Ref.Key()] = true
			}
		}
		for person, k := range in {
			if !slices.ContainsFunc(k, func(key string) bool { return seen[key] }) {
				delete(in, person)
			}
		}
	}
	return slices.DeleteFunc(people, func(h store.PersonHit) bool { return len(in[h.TMDB]) == 0 }), nil
}

// searchID answers a search by ID: the titles it names, as a profile may
// see them (its libraries, its ceilings), the library's first.
func (l Library) searchID(w http.ResponseWriter, r *http.Request, p *store.Profile, q idQuery, out searchResults) {
	out.ByID = &searchByID{ID: q.String(), Invalid: !q.Valid}
	if !q.Valid {
		writeOK(w, out)
		return
	}
	ctx := r.Context()
	keys, instead, err := l.idKeys(ctx, p.AccountID, q)
	if err != nil {
		l.Logger.Warn("searching by ID failed", "err", err)
		keys = nil
	}
	// Only titles known here or on TMDB: an ID nothing knows names none.
	infos, err := l.Provisioner.Store.TitleInfos(ctx, keys, today(), p.TextLanguage)
	if err != nil {
		l.storeError(w, err)
		return
	}
	var known []string
	for _, k := range keys {
		if t := infos[k]; t != nil && (t.Known || len(t.Items) > 0) {
			known = append(known, k)
		}
	}
	all, err := l.titleSummaries(ctx, p, known)
	if err != nil {
		l.storeError(w, err)
		return
	}
	for _, t := range all {
		if t.Availability != "missing" {
			out.Titles = append(out.Titles, t)
		}
	}
	for _, t := range all {
		if t.Availability == "missing" {
			out.Titles = append(out.Titles, t)
		}
	}
	out.ByID.SeriesInstead = instead && len(out.Titles) > 0
	writeOK(w, out)
}
