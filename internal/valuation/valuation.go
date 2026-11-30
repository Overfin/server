// Package valuation values titles: how much each film and each series is
// worth to the people of a server, from what they watch, mark, keep for
// later and ask for, and from what TMDB says of it. The operator weighs
// the criteria; the result is one score per title, from 0 to 100. A
// series is valued whole; its seasons are valued too, but only to order
// them within it: a season's score is its series'.
//
// Values never depend on files or sizes: a title is valued the same way
// whether a library has it or not. Nothing in a value says who did what.
package valuation

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/overfin/server/internal/store"
)

// The criteria, as the operator's weights name them.
const (
	WatchTime  = "watchTime"
	Audience   = "audience"
	Followed   = "followed"
	Favorites  = "favorites"
	Watchlist  = "watchlist"
	Requested  = "requested"
	Rating     = "rating"
	NewRelease = "newRelease"
	// RecentlyAdded is how recently a title arrived in the libraries, so
	// what just came isn't the least valuable for not being watched yet.
	RecentlyAdded = "recentlyAdded"
	Popularity    = "popularity"
	// Tastes is how well a title fits what people here like: what they
	// said, when asked, and what they watch.
	Tastes = "tastes"
)

// Criteria are every criterion, in the order the control panel shows them.
var Criteria = []string{WatchTime, Audience, Followed, Favorites, Watchlist, Requested, Tastes, Rating, NewRelease, RecentlyAdded, Popularity}

// people are the criteria that come from what people do; the others come
// from TMDB.
var people = map[string]bool{WatchTime: true, Audience: true, Followed: true, Favorites: true, Watchlist: true, Requested: true, Tastes: true}

// FromPeople says whether criterion c comes from what people do.
func FromPeople(c string) bool { return people[c] }

// MaxWeight is the highest weight; 0 leaves a criterion out.
const MaxWeight = 10

// Defaults are the weights until the operator sets theirs.
func Defaults() map[string]int {
	return map[string]int{WatchTime: 8, Audience: 6, Followed: 6, Favorites: 5, Watchlist: 6, Requested: 6, Tastes: 5,
		Rating: 5, NewRelease: 3, RecentlyAdded: 5, Popularity: 2}
}

// Weights are saved weights checked and completed: a criterion missing or
// out of range takes its default, an unknown one is dropped.
func Weights(saved map[string]int) map[string]int {
	w := Defaults()
	for _, c := range Criteria {
		if v, ok := saved[c]; ok && v >= 0 && v <= MaxWeight {
			w[c] = v
		}
	}
	return w
}

const (
	// halfLife is how fast viewing fades: half as much after it, once
	// capped (maxViews).
	halfLife = 365 * 24 * time.Hour
	// maxViews is the most views of one title an account counts for: its
	// latest ones.
	maxViews = 3
	// audienceViews is how much of a title an account must have watched
	// (faded, as for watch time) to count in its audience.
	audienceViews = 0.5
	// kidsShare is what a kids profile's doings count for (children
	// rewatch).
	kidsShare = 0.5
	// followWindow is how recently an account must have watched a series
	// to be following it.
	followWindow = 90 * 24 * time.Hour
	// ratingPrior is how many votes a rating needs to count for as much as
	// the average of all titles: TMDB's; imdbPrior, IMDb's, whose titles
	// have far more votes (a film here has hundreds of thousands, most
	// often; the least known, a few thousand).
	ratingPrior = 50
	imdbPrior   = 1000
	// addedFor is how long a title counts as recently added, less and
	// less.
	addedFor = 60 * 24 * time.Hour
	// saidFor is how many full views it takes for what an account watches
	// to count as much as what it said it likes; it counts more and more
	// past that.
	saidFor = 2.0
	// thinAccounts is how many active accounts it takes for what people do
	// to count half: with fewer, the people's part of every score is
	// pulled toward the middle.
	thinAccounts = 2
)

// Title is a film, a series or a season, with how it ranks on each
// criterion: a film or a series among films and series, a season among
// seasons (which only orders a series' seasons).
type Title struct {
	Key       string
	Name      string
	Season    int // seasons only
	InLibrary bool
	// Series is a season's series, by key; "" for a film or a series.
	Series string
	// Parts are its rank on each criterion that applies to it, from 0 (no
	// sign of it, or the lowest) to 1 (the highest).
	Parts map[string]float64
	// Behind is, for each criterion from what people do on this title (not
	// tastes, which come from what they like overall), how many accounts
	// it comes from.
	Behind map[string]int
}

// Measured is every title ranked, as of one moment.
type Measured struct {
	Titles []Title
	// Accounts is how many accounts count (active ones).
	Accounts int
}

// Measure ranks every title of f on every criterion, as of now.
func Measure(f *store.ValuationFacts, now time.Time) *Measured {
	raw := map[string]map[string]float64{} // criterion → title key → measure
	for _, c := range Criteria {
		raw[c] = map[string]float64{}
	}
	active := map[string]float64{} // account → its weight: 1, or kidsShare when only kids profiles
	for _, p := range f.Profiles {
		if p.Active {
			active[p.AccountID] = max(active[p.AccountID], share(p))
		}
	}
	// seasons lists each series' valued seasons, by series key.
	seasons := map[string][]*store.ValuedTitle{}
	for _, t := range f.Titles {
		if r, _ := store.ParseTitleKey(t.Key); r.Kind == "season" {
			seasons[r.Series().Key()] = append(seasons[r.Series().Key()], t)
		}
	}
	// seriesOf is each valued season's series, by key.
	seriesOf := map[string]string{}
	for key, list := range seasons {
		for _, t := range list {
			seriesOf[t.Key] = key
		}
	}
	// whole adds each series to m, from its seasons: every account any of
	// them counts, for the most it counts for in one.
	whole := func(m map[string]map[string]float64) {
		bySeries := map[string]map[string]float64{}
		for key, byAccount := range m {
			s, ok := seriesOf[key]
			if !ok {
				continue
			}
			if bySeries[s] == nil {
				bySeries[s] = map[string]float64{}
			}
			for a, v := range byAccount {
				bySeries[s][a] = max(bySeries[s][a], v)
			}
		}
		for s, byAccount := range bySeries {
			m[s] = byAccount
		}
	}
	// counted collects, per title, the most each account counts for.
	counted := func() map[string]map[string]float64 { return map[string]map[string]float64{} }
	add := func(m map[string]map[string]float64, key, account string, v float64) {
		if m[key] == nil {
			m[key] = map[string]float64{}
		}
		m[key][account] = max(m[key][account], v)
	}

	// Watch time, audience and following, from viewings.
	watches := map[string]map[string][]watch{} // title → account → what it watched of it
	type follow struct {
		last   time.Time
		season int
		share  float64
	}
	follows := map[string]map[string]follow{} // series → account
	for _, v := range f.Viewings {
		p, ok := f.Profiles[v.ProfileID]
		if !ok || !p.Active {
			continue
		}
		r, ok := f.Ref(v.Title)
		if !ok {
			continue
		}
		key := r.Key()
		var length, part float64 = 0, 1
		if r.Kind == "episode" {
			key = r.SeasonOf().Key()
		}
		t := f.Titles[key]
		if t == nil {
			continue
		}
		if r.Kind == "episode" {
			length, part = episodeShare(t, r.Episode)
		} else {
			length = float64(t.RuntimeMs)
		}
		n := float64(v.PlayCount)
		if v.Played && n < 1 {
			n = 1
		}
		if v.PositionMs > 0 && length > 0 {
			n += math.Min(float64(v.PositionMs)/length, 1)
		}
		if n <= 0 {
			continue
		}
		at := v.LastPlayed
		if at.IsZero() {
			at = v.Updated
		}
		if watches[key] == nil {
			watches[key] = map[string][]watch{}
		}
		watches[key][p.AccountID] = append(watches[key][p.AccountID], watch{n: n * part * share(p), fade: fading(now, at), share: share(p)})
		if r.Kind == "episode" {
			s := r.Series().Key()
			if follows[s] == nil {
				follows[s] = map[string]follow{}
			}
			fl := follows[s][p.AccountID]
			if at.After(fl.last) {
				fl.last = at
			}
			fl.season = max(fl.season, r.Season)
			fl.share = max(fl.share, share(p))
			follows[s][p.AccountID] = fl
		}
	}
	// Each account's views of a title: its latest maxViews, each faded by
	// its age. It counts in the audience once that's audienceViews.
	views := map[string]map[string]float64{} // title → account → views, capped and faded
	audience := counted()
	for key, byAccount := range watches {
		views[key] = map[string]float64{}
		for account, ws := range byAccount {
			n := viewsOf(ws)
			views[key][account] = n
			raw[WatchTime][key] += n
			if s, ok := seriesOf[key]; ok {
				raw[WatchTime][s] += n // a series' is its seasons'
			}
			if n >= audienceViews {
				most := 0.0
				for _, w := range ws {
					most = max(most, w.share)
				}
				add(audience, key, account, most)
			}
		}
	}
	tastes(f, views, active, raw[Tastes])
	for key, v := range raw[Tastes] {
		if s, ok := seriesOf[key]; ok {
			raw[Tastes][s] = max(raw[Tastes][s], v) // its seasons' kind and genres are its own
		}
	}
	whole(audience)
	sum(raw[Audience], audience)
	followed := counted()
	for series, byAccount := range follows {
		for account, fl := range byAccount {
			if now.Sub(fl.last) > followWindow {
				continue
			}
			// The season they're on and those after it.
			for _, t := range seasons[series] {
				if t.Season >= fl.season && t.Season > 0 {
					add(followed, t.Key, account, fl.share)
				}
			}
		}
	}
	whole(followed)
	sum(raw[Followed], followed)

	// What people marked, keep for later, and asked for.
	each := func(key string, fn func(t *store.ValuedTitle)) {
		r, ok := f.Ref(key)
		if !ok {
			return
		}
		switch r.Kind {
		case "series":
			for _, t := range seasons[r.Key()] {
				fn(t)
			}
		case "episode":
			if t := f.Titles[r.SeasonOf().Key()]; t != nil {
				fn(t)
			}
		default:
			if t := f.Titles[r.Key()]; t != nil {
				fn(t)
			}
		}
	}
	marked := map[string]map[string]map[string]float64{}
	for c, list := range map[string][]store.ProfileTitle{Favorites: f.Favorites, Watchlist: f.Interests} {
		m := counted()
		marked[c] = m
		for _, pt := range list {
			p, ok := f.Profiles[pt.ProfileID]
			if !ok || !p.Active {
				continue
			}
			each(pt.Title, func(t *store.ValuedTitle) { add(m, t.Key, p.AccountID, share(p)) })
		}
		whole(m)
		sum(raw[c], m)
	}
	requested := counted()
	for _, a := range f.Requests {
		if active[a.AccountID] == 0 {
			continue
		}
		each(a.Title, func(t *store.ValuedTitle) { add(requested, t.Key, a.AccountID, 1) })
	}
	whole(requested)
	sum(raw[Requested], requested)

	// How many accounts each title's part comes from, per criterion.
	behind := map[string]map[string]int{}
	for c, m := range map[string]map[string]map[string]float64{Audience: audience, Followed: followed, Requested: requested} {
		behind[c] = map[string]int{}
		for key, byAccount := range m {
			behind[c][key] = len(byAccount)
		}
	}
	whole(views) // after tastes, which reads films and seasons only
	behind[WatchTime] = map[string]int{}
	for key, byAccount := range views {
		behind[WatchTime][key] = len(byAccount)
	}
	for c, m := range marked {
		behind[c] = map[string]int{}
		for key, byAccount := range m {
			behind[c][key] = len(byAccount)
		}
	}

	// The rating weighted by its votes, so a few votes can't make or break
	// a title: IMDb's when there is one (the operator has IMDb's data on),
	// TMDB's otherwise, each pulled toward its own titles' average. Then
	// what TMDB says: how recent, how popular.
	var imdbMean, tmdbMean average
	for _, t := range f.Titles {
		switch {
		case t.IMDbVotes > 0:
			imdbMean.add(t.IMDbRating)
		case t.Votes > 0:
			tmdbMean.add(t.Rating)
		}
	}
	for _, t := range f.Titles {
		if t.IMDbVotes > 0 {
			v := float64(t.IMDbVotes)
			raw[Rating][t.Key] = (v*t.IMDbRating + imdbPrior*imdbMean.of()) / (v + imdbPrior)
		} else {
			v := float64(t.Votes)
			raw[Rating][t.Key] = (v*t.Rating + ratingPrior*tmdbMean.of()) / (v + ratingPrior)
		}
		if !t.Released.IsZero() {
			raw[NewRelease][t.Key] = float64(t.Released.Unix())/86400 + 1e6 // in days, above 0 for any date
		}
		raw[Popularity][t.Key] = t.Popularity
		if !t.Added.IsZero() {
			raw[RecentlyAdded][t.Key] = math.Max(1-math.Max(now.Sub(t.Added).Hours(), 0)/addedFor.Hours(), 0)
		}
		// A series: its own rating (IMDb's, else TMDB's, which a season
		// carries), its latest season, its popularity, its latest arrival.
		if s, ok := seriesOf[t.Key]; ok {
			if t.TitleVotes > 0 {
				v := float64(t.TitleVotes)
				raw[Rating][s] = (v*t.TitleRating + imdbPrior*imdbMean.of()) / (v + imdbPrior)
			} else if _, rated := raw[Rating][s]; !rated {
				v := float64(t.Votes)
				raw[Rating][s] = (v*t.Rating + ratingPrior*tmdbMean.of()) / (v + ratingPrior)
			}
			raw[NewRelease][s] = max(raw[NewRelease][s], raw[NewRelease][t.Key])
			raw[Popularity][s] = max(raw[Popularity][s], t.Popularity)
			raw[RecentlyAdded][s] = max(raw[RecentlyAdded][s], raw[RecentlyAdded][t.Key])
		}
	}

	out := &Measured{Titles: make([]Title, 0, len(f.Titles))}
	for _, w := range active {
		if w > 0 {
			out.Accounts++
		}
	}
	// Films and series rank together, seasons among seasons; a rating
	// ranks among its own kind (films', series', seasons'): series are
	// rated higher than films, which says nothing of their worth here.
	ranks := map[string]map[string]float64{}
	for _, c := range Criteria {
		films, series, seasonal := map[string]float64{}, map[string]float64{}, map[string]float64{}
		for key, v := range raw[c] {
			switch {
			case seriesOf[key] != "":
				seasonal[key] = v
			case seasons[key] != nil:
				series[key] = v
			default:
				films[key] = v
			}
		}
		ranks[c] = rank(seasonal)
		if c == Rating {
			maps.Copy(ranks[c], rank(films))
			maps.Copy(ranks[c], rank(series))
			continue
		}
		maps.Copy(films, series)
		maps.Copy(ranks[c], rank(films))
	}
	for key, list := range seasons {
		in := false
		for _, t := range list {
			in = in || t.InLibrary
		}
		v := Title{Key: key, Name: list[0].Name, InLibrary: in, Parts: map[string]float64{}, Behind: map[string]int{}}
		for c, byKey := range behind {
			if n := byKey[key]; n > 0 {
				v.Behind[c] = n
			}
		}
		for _, c := range Criteria {
			if c == RecentlyAdded && !in {
				continue
			}
			v.Parts[c] = ranks[c][key]
		}
		out.Titles = append(out.Titles, v)
	}
	for _, t := range f.Titles {
		v := Title{Key: t.Key, Name: t.Name, Season: t.Season, InLibrary: t.InLibrary, Series: seriesOf[t.Key], Parts: map[string]float64{}, Behind: map[string]int{}}
		for c, byKey := range behind {
			if n := byKey[t.Key]; n > 0 {
				v.Behind[c] = n
			}
		}
		for _, c := range Criteria {
			if c == Followed && t.Episodes == nil {
				continue // films aren't followed
			}
			if c == RecentlyAdded && !t.InLibrary {
				continue // what isn't here hasn't arrived
			}
			v.Parts[c] = ranks[c][t.Key]
		}
		out.Titles = append(out.Titles, v)
	}
	sort.Slice(out.Titles, func(i, j int) bool { return out.Titles[i].Key < out.Titles[j].Key })
	return out
}

// average is the average of ratings, 6.5 until there's one.
type average struct{ total, n float64 }

func (a *average) add(rating float64) { a.total += rating; a.n++ }

func (a *average) of() float64 {
	if a.n == 0 {
		return 6.5
	}
	return a.total / a.n
}

// tastes measures how well each title fits what the active accounts like,
// one voice each: what each said (when asked), and what it watches, the
// latter counting more as its viewing grows. A title fits an account by
// its kind (series or film) and by its genres; wanting kids' content (or
// having a kids profile) adds children's content (store.KidsTitle) to what
// it likes.
func tastes(f *store.ValuationFacts, views map[string]map[string]float64, active map[string]float64, dst map[string]float64) {
	type taste struct {
		watched float64         // full views, as counted for watch time
		series  float64         // of which seasons
		genres  map[int]float64 // of which each genre
	}
	watched := map[string]*taste{}
	for key, byAccount := range views {
		t := f.Titles[key]
		for account, n := range byAccount {
			w := watched[account]
			if w == nil {
				w = &taste{genres: map[int]float64{}}
				watched[account] = w
			}
			w.watched += n
			if t.Episodes != nil {
				w.series += n
			}
			for _, g := range t.Genres {
				w.genres[g] += n
			}
		}
	}
	// An account wants children's content when it has a kids profile, or
	// another of its profiles set "Contenu pour enfants".
	kidsProfile := map[string]bool{}
	for _, p := range f.Profiles {
		if p.Active && (p.Kids || p.ChildrensContent) {
			kidsProfile[p.AccountID] = true
		}
	}
	for account, weight := range active {
		if weight == 0 {
			continue
		}
		said, asked := f.Tastes[account]
		w := watched[account]
		if !asked && w == nil && !kidsProfile[account] {
			continue // nothing known of its tastes
		}
		// How much what it watches counts against what it said.
		trust := 1.0
		if asked || kidsProfile[account] {
			trust = 0
			if w != nil {
				trust = w.watched / (w.watched + saidFor)
			}
		}
		liked := map[int]bool{}
		for _, g := range said.LikedGenres() {
			liked[g] = true
		}
		for key, t := range f.Titles {
			isSeries := t.Episodes != nil
			// By kind: what it said it prefers, and its share of each.
			kindSaid := 0.5
			switch {
			case said.Prefer == "series" && isSeries, said.Prefer == "movies" && !isSeries:
				kindSaid = 1
			case said.Prefer == "series", said.Prefer == "movies":
				kindSaid = 0
			}
			var kindWatched, genreWatched float64
			if w != nil && w.watched > 0 {
				kindWatched = w.series / w.watched
				if !isSeries {
					kindWatched = 1 - kindWatched
				}
				for _, g := range t.Genres {
					genreWatched = math.Max(genreWatched, w.genres[g]/w.watched)
				}
			}
			genreSaid := 0.0
			for _, g := range t.Genres {
				if liked[g] {
					genreSaid = 1
				}
			}
			if kidsProfile[account] && store.KidsTitle(t.Genres, t.Age) {
				genreSaid = 1
			}
			fit := trust*(kindWatched+genreWatched)/2 + (1-trust)*(kindSaid+genreSaid)/2
			dst[key] += weight * fit
		}
	}
}

// watch is what an account watched of a title, one profile's viewing:
// its views (a kids profile's at its share), how much they still count
// (fading), and its profile's share.
type watch struct {
	n, fade, share float64
}

// fading is how much a view at at still counts, as of now: half after
// halfLife, a quarter after twice that.
func fading(now, at time.Time) float64 {
	return math.Pow(0.5, math.Max(now.Sub(at).Hours(), 0)/halfLife.Hours())
}

// viewsOf is how many views an account's watches of a title count for:
// its latest maxViews, each faded by its age (the cap first, then the
// fading).
func viewsOf(ws []watch) float64 {
	slices.SortFunc(ws, func(a, b watch) int { return cmp.Compare(b.fade, a.fade) }) // latest first
	left, n := float64(maxViews), 0.0
	for _, w := range ws {
		taken := math.Min(w.n, left)
		left -= taken
		n += taken * w.fade
	}
	return n
}

// share is what a profile's doings count for.
func share(p store.ValuationProfile) float64 {
	if p.Kids {
		return kidsShare
	}
	return 1
}

// sum adds up, per title, what each account counts for.
func sum(dst map[string]float64, m map[string]map[string]float64) {
	for key, byAccount := range m {
		for _, v := range byAccount {
			dst[key] += v
		}
	}
}

// episodeShare is an episode's length (0 when unknown) and its share of its
// season: by length, an episode of unknown length counting as long as the
// season's average.
func episodeShare(t *store.ValuedTitle, episode int) (length, part float64) {
	var known, sum float64
	for _, ms := range t.Episodes {
		if ms > 0 {
			known++
			sum += float64(ms)
		}
	}
	n := float64(len(t.Episodes))
	if n == 0 {
		return 0, 1
	}
	if known == 0 {
		return 0, 1 / n
	}
	avg := sum / known
	length = float64(t.Episodes[episode])
	if length <= 0 {
		length = avg
	}
	return length, length / (sum + (n-known)*avg)
}

// rank turns measures into ranks among the titles that have some: the
// lowest just above 0, the highest 1, equal measures equal ranks. A title
// with no measure (or 0) has 0.
func rank(m map[string]float64) map[string]float64 {
	type kv struct {
		key string
		v   float64
	}
	var list []kv
	for k, v := range m {
		// Rounded, so ten tenths of a view equal one.
		if v = math.Round(v*1e6) / 1e6; v > 0 {
			list = append(list, kv{k, v})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v < list[j].v })
	out := make(map[string]float64, len(list))
	n := float64(len(list))
	for i := 0; i < len(list); {
		j := i
		for j < len(list) && list[j].v == list[i].v {
			j++
		}
		// Ties share the average of their positions (1-based).
		r := (float64(i+1) + float64(j)) / 2 / n
		for _, e := range list[i:j] {
			out[e.key] = r
		}
		i = j
	}
	return out
}

// Value is a title's score under some weights.
type Value struct {
	*Title
	// Score is from 0 to 100: a season's is its series'.
	Score float64
	// Place is a season's place among its series' seasons by their own
	// value, 1 the most valuable; 0 for a film or a series.
	Place int
}

// Score is t's value under the weights w, with accounts active accounts:
// the weighted average of its ranks, scaled to 100. With few accounts,
// the part that comes from what people do is pulled toward the middle, so
// one person's habits don't make a title the most or the least valuable.
// With every weight at 0, every title scores 50.
func Score(t *Title, w map[string]int, accounts int) float64 {
	var wp, sp, wn, sn float64
	for c, part := range t.Parts {
		weight := float64(w[c])
		if people[c] {
			wp += weight
			sp += weight * part
		} else {
			wn += weight
			sn += weight * part
		}
	}
	if wp+wn == 0 {
		return 50
	}
	if wp > 0 {
		trust := float64(accounts) / float64(accounts+thinAccounts)
		sp = wp * (0.5 + (sp/wp-0.5)*trust)
	}
	return math.Round((sp+sn)/(wp+wn)*1000) / 10
}

// Scored scores every measured title under w, the most valuable first
// (then by key, so the order is stable).
func (m *Measured) Scored(w map[string]int) []Value {
	out := make([]Value, len(m.Titles))
	whole := map[string]float64{}  // series key → its score
	own := map[string]float64{}    // season key → its own score
	bySeries := map[string][]int{} // series key → its seasons, by index
	for i := range m.Titles {
		t := &m.Titles[i]
		out[i] = Value{Title: t, Score: Score(t, w, m.Accounts)}
		if t.Series != "" {
			own[t.Key] = out[i].Score
			bySeries[t.Series] = append(bySeries[t.Series], i)
		} else {
			whole[t.Key] = out[i].Score
		}
	}
	for series, list := range bySeries {
		sort.SliceStable(list, func(a, b int) bool {
			ta, tb := out[list[a]], out[list[b]]
			if own[ta.Key] != own[tb.Key] {
				return own[ta.Key] > own[tb.Key]
			}
			return ta.Season < tb.Season
		})
		for place, i := range list {
			out[i].Score, out[i].Place = whole[series], place+1
		}
	}
	// Ties go by key: the titles come from maps, in no set order, and a
	// rank that changed at each pass would mean nothing. A series' seasons
	// stay together, in their place.
	group := func(v Value) string { return cmp.Or(v.Title.Series, v.Title.Key) }
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if gi, gj := group(out[i]), group(out[j]); gi != gj {
			return gi < gj
		}
		if out[i].Place != out[j].Place {
			return out[i].Place < out[j].Place
		}
		return out[i].Title.Key < out[j].Title.Key
	})
	return out
}
