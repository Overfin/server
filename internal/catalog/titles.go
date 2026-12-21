package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// TitleSource is where the library's titles are described: TMDB itself.
type TitleSource interface {
	Title(ctx context.Context, kind string, tmdbID int) (*tmdb.Full, error)
	Season(ctx context.Context, seriesID, season int) (*tmdb.SeasonFull, error)
	// Seasons are several seasons, a few per request; those it lacks are
	// left out.
	Seasons(ctx context.Context, seriesID int, seasons []int) (map[int]*tmdb.SeasonFull, error)
	// Find is the TMDB ID an IMDb or TVDB ID names.
	Find(ctx context.Context, kind, source, id string) (int, error)
	Person(ctx context.Context, id int) (*tmdb.PersonFull, error)
	Release(ctx context.Context, kind string, tmdbID int) (*tmdb.Release, error)
	Search(ctx context.Context, query string) ([]tmdb.Title, []tmdb.PersonHit, error)
	// SearchKind finds films or series by name, from a year (0: any).
	SearchKind(ctx context.Context, kind, query string, year int) ([]tmdb.Found, error)
}

// Titles keeps what TMDB says about every film and series the library has,
// in Overfin's database: its page (name, year, overview, genres, runtime,
// cast), its images, and each of its seasons with their episodes, by title
// key, refreshed in the background within TMDB's six months. Everything
// people see about a title comes from here.
type Titles struct {
	// Source is the current source, nil when there's none.
	Source func() TitleSource
	// Rematch has the index match again the titles of items (their
	// folders), for titles TMDB removed (index.Builder's Rematch); nil:
	// none, a removed title waits for an admin.
	Rematch func(ctx context.Context, items []string) error
	Store   *store.Store
	Logger  *slog.Logger
	// Every is how often it looks for titles to fetch; Pause, how long it
	// waits between two requests, to go easy on TMDB.
	Every time.Duration
	Pause time.Duration

	wake chan struct{}
	now  func() time.Time

	// answers are TMDB's recent answers about IDs (FindByID, and the
	// titles FetchTitle found TMDB doesn't have), by "imdb:tt0133093",
	// "tvdb:81189" or "movie/603": a search or a page asked again soon
	// doesn't ask TMDB again.
	mu      sync.Mutex
	answers map[string]answer
	// namesTried: when each series' specials' English names were last
	// asked (specialNames).
	namesTried map[string]time.Time
	// fetchFailed: when each title whose fetch failed last did, by key
	// (a lookup by IMDb or TVDB ID, by "find:" and that ID): left for
	// failedFor, so the titles always failing don't stop, at the
	// head of the list each pass, those behind them.
	fetchFailed map[string]time.Time
}

// failedFor is how long a title whose fetch failed is left.
const failedFor = time.Hour

// answer is what TMDB said of an ID, and when.
type answer struct {
	named []tmdb.Named
	at    time.Time
}

// answersFor is how long TMDB's answers about IDs are kept; answersMost,
// how many at most.
const (
	answersFor  = 24 * time.Hour
	answersMost = 5000
)

// recalled is TMDB's recent answer about id, when there's one.
func (a *Titles) recalled(id string) ([]tmdb.Named, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	got, ok := a.answers[id]
	if !ok || a.clock().Sub(got.at) >= answersFor {
		return nil, false
	}
	return got.named, true
}

// remember keeps TMDB's answer about id.
func (a *Titles) remember(id string, named []tmdb.Named) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	if a.answers == nil {
		a.answers = map[string]answer{}
	}
	if len(a.answers) >= answersMost {
		for k, v := range a.answers {
			if now.Sub(v.at) >= answersFor {
				delete(a.answers, k)
			}
		}
		if len(a.answers) >= answersMost {
			clear(a.answers)
		}
	}
	a.answers[id] = answer{named: named, at: now}
}

// forget drops what was kept about id.
func (a *Titles) forget(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.answers, id)
}

// Finder is TMDB, asked what an IMDb or TVDB ID names.
type Finder interface {
	FindAll(ctx context.Context, source, id string) ([]tmdb.Named, error)
}

// FindByID returns what an IMDb ("imdb") or TVDB ("tvdb") ID names on
// TMDB: asked once, then the answer is kept a day, none included. may,
// when set, says whether TMDB may be asked now (an account's limit); when
// it may not, or without TMDB, ErrNotFound.
func (a *Titles) FindByID(ctx context.Context, source, id string, may func() bool) ([]tmdb.Named, error) {
	key := source + ":" + id
	if named, ok := a.recalled(key); ok {
		return named, nil
	}
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src, ok := a.Source().(Finder)
	if !ok || src == nil || (may != nil && !may()) {
		return nil, tmdb.ErrNotFound
	}
	named, err := src.FindAll(ctx, source, id)
	if errors.Is(err, tmdb.ErrNotFound) {
		named, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.remember(key, named)
	return named, nil
}

// searchReleases is how many releases a search asks TMDB for at the same
// time.
const searchReleases = 5

// TitlesFresh is how long a title's data stays before it's fetched again.
const TitlesFresh = 120 * 24 * time.Hour

// NewTitles returns the titles' keeper.
func NewTitles(source func() TitleSource, st *store.Store, logger *slog.Logger, every, pause time.Duration) *Titles {
	return &Titles{Source: source, Store: st, Logger: logger, Every: every, Pause: pause, wake: make(chan struct{}, 1)}
}

func (a *Titles) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// Wake asks for a pass now, for example after TMDB's language changed.
func (a *Titles) Wake() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Run makes a pass now, then every Every and whenever woken, until ctx
// ends.
func (a *Titles) Run(ctx context.Context) {
	for {
		if err := a.Once(ctx); err != nil && ctx.Err() == nil {
			a.Logger.Error("catalog: fetching titles failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		case <-time.After(a.Every):
		}
	}
}

// Once deletes what's too old to keep, then fetches every library title's
// data not fetched for a while. A title TMDB fails on is left for the next pass;
// ten failures in a row stop this one.
func (a *Titles) Once(ctx context.Context) error {
	if err := a.Store.PurgeArtwork(ctx, a.clock().Add(-Kept)); err != nil {
		return err
	}
	if err := a.Store.PurgeSeasons(ctx, a.clock().Add(-Kept)); err != nil {
		return err
	}
	if err := a.Store.PurgePeople(ctx, a.clock().Add(-Kept)); err != nil {
		return err
	}
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := a.Source()
	if src == nil {
		return nil
	}
	if err := a.Store.FillSearchNames(ctx); err != nil {
		return err
	}
	if err := a.find(ctx, src); err != nil {
		return err
	}
	if err := a.specialNames(ctx, src); err != nil {
		return err
	}
	// A title a paired server has under another TMDB ID than the
	// library's, with the same IMDb ID: the library's page is fetched
	// again, whose 404 says TMDB merged it (retire).
	if n, err := a.Store.RefetchIMDbConflicts(ctx, a.clock().Add(-24*time.Hour)); err != nil {
		return err
	} else if n > 0 {
		a.Logger.Info("catalog: titles a paired server has under another TMDB ID, fetched again", "titles", n)
	}
	fetched, streak := 0, 0
	// Those that failed lately are left this pass (fetchFailed).
	failed := map[string]bool{}
	a.mu.Lock()
	for k, at := range a.fetchFailed {
		if a.clock().Sub(at) < failedFor {
			failed[k] = true
		} else {
			delete(a.fetchFailed, k)
		}
	}
	a.mu.Unlock()
	defer func() {
		if fetched > 0 {
			a.Logger.Info("catalog: titles fetched from TMDB", "titles", fetched)
		}
		if len(failed) > 0 {
			a.Logger.Warn("catalog: some titles couldn't be fetched from TMDB; tried again next time", "titles", len(failed))
		}
	}()
	for {
		todo, err := a.Store.ArtworkToFetch(ctx, a.clock().Add(-TitlesFresh), 100+len(failed))
		if err != nil {
			return err
		}
		progress := false
		for _, t := range todo {
			if failed[t.Key()] {
				continue
			}
			// TMDB removed meanwhile: its data was just deleted, and none is
			// written back.
			if a.Source() == nil {
				return nil
			}
			progress = true
			lang, err := a.Store.TMDBLanguage(ctx)
			if err != nil {
				return err
			}
			images, err := a.fetch(ctx, src, t)
			// TMDB's language changed meanwhile: what was read is in the
			// old one, and the title, asked for again, isn't marked
			// fetched (it's read again in the new one).
			if now, lerr := a.Store.TMDBLanguage(ctx); lerr != nil {
				return lerr
			} else if err == nil && now != lang {
				continue
			}
			switch {
			case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
				return err
			case err != nil:
				failed[t.Key()] = true
				a.mu.Lock()
				if a.fetchFailed == nil {
					a.fetchFailed = map[string]time.Time{}
				}
				a.fetchFailed[t.Key()] = a.clock()
				a.mu.Unlock()
				if streak++; streak == 10 {
					return err
				}
				continue
			}
			streak = 0
			if err := a.Store.SetArtwork(ctx, t, images, a.clock()); err != nil {
				return err
			}
			fetched++
		}
		if !progress {
			break
		}
	}
	n, err := a.describePicks(ctx, src)
	fetched += n
	return err
}

// describePicks fetches the pages of the picks the libraries lack (their
// seasons come with a series' page, without their episodes), and says how
// many it fetched. A title TMDB fails on is left for the next pass.
func (a *Titles) describePicks(ctx context.Context, src TitleSource) (int, error) {
	fetched, streak := 0, 0
	// Those that failed lately are left this pass (fetchFailed).
	failed := map[string]bool{}
	a.mu.Lock()
	for k, at := range a.fetchFailed {
		if a.clock().Sub(at) < failedFor {
			failed[k] = true
		} else {
			delete(a.fetchFailed, k)
		}
	}
	a.mu.Unlock()
	for {
		todo, err := a.Store.PicksToDescribe(ctx, a.clock().Add(-TitlesFresh), 100+len(failed))
		if err != nil {
			return fetched, err
		}
		progress := false
		for _, t := range todo {
			if failed[t.Key()] {
				continue
			}
			if a.Source() == nil {
				return fetched, nil
			}
			progress = true
			id, err := strconv.Atoi(t.TMDB)
			if err == nil {
				_, err = a.page(ctx, src, t.Kind, id, map[string]map[string]string{})
			}
			switch {
			case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
				return fetched, err
			case errors.Is(err, tmdb.ErrNotFound):
				// TMDB doesn't know it (any more): as fetch does, done for
				// now, rather than asked again every pass.
				if err := a.Store.PickUnknown(ctx, t.Kind, t.TMDB, a.clock()); err != nil {
					return fetched, err
				}
				streak = 0
			case err != nil:
				failed[t.Key()] = true
				a.mu.Lock()
				if a.fetchFailed == nil {
					a.fetchFailed = map[string]time.Time{}
				}
				a.fetchFailed[t.Key()] = a.clock()
				a.mu.Unlock()
				if streak++; streak == 10 {
					return fetched, err
				}
			default:
				streak = 0
				fetched++
			}
			if err := a.pause(ctx); err != nil {
				return fetched, err
			}
		}
		if !progress {
			return fetched, nil
		}
	}
}

// fetch reads and keeps a library title's page and seasons, and returns its
// images, its seasons' and episodes' included, by title key.
func (a *Titles) fetch(ctx context.Context, src TitleSource, t store.ArtworkTarget) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	id, err := strconv.Atoi(t.TMDB)
	if err != nil {
		return out, nil
	}
	seasons, err := a.page(ctx, src, t.Kind, id, out)
	if errors.Is(err, tmdb.ErrNotFound) {
		// TMDB doesn't know it (any more): merged into another entry, its
		// items move there; else nothing to show but its file.
		if err := a.retire(ctx, src, t.Kind, t.TMDB); err != nil {
			return nil, err
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := a.pause(ctx); err != nil {
		return nil, err
	}
	// Every season TMDB lists, and any other the library has, a few per
	// request.
	for _, n := range t.Seasons {
		if !slices.Contains(seasons, n) {
			seasons = append(seasons, n)
		}
	}
	if len(seasons) == 0 {
		return out, nil
	}
	got, gone, err := orderSeasons(ctx, a.Store, src, id, nil)
	if gone && err == nil {
		return out, a.pause(ctx) // kept as they are (orderSeasons)
	}
	arranged := got != nil
	if arranged && err == nil {
		// Which episode each file is stays TMDB's own order.
		var own map[int]*tmdb.SeasonFull
		if own, err = ownSeasons(ctx, src, id); err == nil {
			err = a.Store.SetOwnSeasons(ctx, t.TMDB, a.englishSpecials(ctx, id, storeSeasons(own)), a.clock())
		}
	}
	if got == nil && err == nil {
		got, err = src.Seasons(ctx, id, seasons)
	}
	if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
		return nil, err
	}
	for _, n := range seasons {
		if se := got[n]; se != nil {
			if err := a.keepSeason(ctx, id, se, arranged, out); err != nil {
				return nil, err
			}
		}
	}
	return out, a.pause(ctx)
}

// page reads and keeps a film's or a series' page, adds its images to
// images, and returns the seasons TMDB lists.
func (a *Titles) page(ctx context.Context, src TitleSource, kind string, id int, images map[string]map[string]string) ([]int, error) {
	full, err := src.Title(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	det := store.TitleDetails{Genres: full.Genres, Runtime: full.Runtime, Tagline: full.Tagline,
		OriginalName: full.OriginalName, Language: full.Language, Names: full.Names,
		ReleaseDate: full.ReleaseDate, LastAirDate: full.LastAirDate, Studios: full.Studios, Networks: full.Networks,
		Countries: full.Countries, Status: full.Status, SeasonCount: full.SeasonCount, EpisodeCount: full.EpisodeCount,
		IMDb: full.IMDb, Trailer: full.Trailer}
	if full.TVDB > 0 {
		det.TVDB = strconv.Itoa(full.TVDB)
	}
	for _, c := range full.Crew {
		cm := store.CastMember{Name: c.Name, Character: c.Character, Profile: c.Profile}
		if c.ID > 0 {
			cm.TMDB = strconv.Itoa(c.ID)
		}
		det.Crew = append(det.Crew, cm)
	}
	for _, c := range full.Cast {
		cm := store.CastMember{Name: c.Name, Character: c.Character, Profile: c.Profile}
		if c.ID > 0 {
			cm.TMDB = strconv.Itoa(c.ID)
		}
		det.Cast = append(det.Cast, cm)
	}
	var seasons []int
	for _, se := range full.Seasons {
		det.Seasons = append(det.Seasons, store.SeasonInfo{Number: se.Number, Name: se.Name, EpisodeCount: se.EpisodeCount,
			AirDate: se.AirDate})
		seasons = append(seasons, se.Number)
	}
	// A series in another order lists that order's seasons.
	if kind == "series" {
		ordered, _, err := orderSeasons(ctx, a.Store, src, id, full)
		if err != nil {
			return nil, err
		}
		if ordered != nil {
			det.Seasons, seasons = seasonInfos(ordered), slices.Sorted(maps.Keys(ordered))
		}
	}
	// Similar titles: kept like a list's, so they can be shown.
	similar := make([]store.Title, 0, len(full.Similar))
	for _, t := range full.Similar {
		st := StoreTitle(t)
		similar = append(similar, st)
		det.Similar = append(det.Similar, st.TMDB)
	}
	raw, err := json.Marshal(det)
	if err != nil {
		return nil, err
	}
	title := store.Title{Kind: kind, TMDB: strconv.Itoa(id), Name: full.Name, Year: full.Year, Overview: full.Overview,
		Poster: full.Artwork.Poster, Backdrop: full.Artwork.Backdrop, ReleaseDate: full.ReleaseDate, Rating: full.Rating, Votes: full.Votes,
		Popularity: full.Popularity, Collection: full.Collection, Keywords: full.Keywords, IMDb: full.IMDb, Wikidata: full.Wikidata,
		TVDB: det.TVDB}
	for _, g := range full.GenreIDs {
		title.Genres = append(title.Genres, store.TitleGenre{ID: g.ID, Name: g.Name})
	}
	if err := a.Store.PutTitles(ctx, similar, a.clock()); err != nil {
		return nil, err
	}
	if err := a.Store.SetTitleDetails(ctx, title, raw, a.clock()); err != nil {
		return nil, err
	}
	// Its certifications came along: the ratings keeper needn't ask.
	if r := full.Release; r != nil {
		if err := a.Store.SetTitleRatings(ctx, store.RatedTitle{Kind: kind, TMDB: title.TMDB}, r.Ratings, r.Released, r.AtHome, a.clock()); err != nil {
			return nil, err
		}
	}
	images[kind+"/tmdb/"+title.TMDB] = map[string]string{"poster": full.Artwork.Poster, "backdrop": full.Artwork.Backdrop, "logo": full.Artwork.Logo,
		"textless": full.Artwork.Textless}
	return seasons, nil
}

// season reads and keeps one of a series' seasons with its episodes, and
// adds their images to images.
func (a *Titles) season(ctx context.Context, src TitleSource, series, n int, images map[string]map[string]string) error {
	ordered, gone, err := orderSeasons(ctx, a.Store, src, series, nil)
	if err != nil || gone {
		return err // gone: kept as they are (orderSeasons)
	}
	if ordered != nil {
		if se := ordered[n]; se != nil {
			return a.keepSeason(ctx, series, se, true, images)
		}
		return tmdb.ErrNotFound
	}
	season, err := src.Season(ctx, series, n)
	if err != nil {
		return err
	}
	return a.keepSeason(ctx, series, season, false, images)
}

// keepSeason keeps one of a series' seasons with its episodes, and adds
// their images to images. Specials keep their names in English too, when
// the server's language isn't English: files are named in it, and a file's
// title tells a special numbered otherwise in it than on TMDB.
func (a *Titles) keepSeason(ctx context.Context, series int, season *tmdb.SeasonFull, arranged bool, images map[string]map[string]string) error {
	n := season.Number
	kept := store.Season{Number: n, Name: season.Name, Overview: season.Overview, AirDate: season.AirDate, Poster: season.Poster, Arranged: arranged}
	sk := "series/tmdb/" + strconv.Itoa(series) + "/s" + strconv.Itoa(n)
	images[sk] = map[string]string{"poster": season.Poster}
	var english map[int]string
	if n == 0 && len(season.Episodes) > 0 {
		if src, ok := a.Source().(interface {
			EnglishNamesByID(ctx context.Context, seriesID, season int) (map[int]string, error)
		}); ok {
			var err error
			if english, err = src.EnglishNamesByID(ctx, series, 0); err != nil {
				a.Logger.Warn("catalog: specials' English names", "series", series, "err", err)
			}
		}
	}
	for _, e := range season.Episodes {
		ep := storeEpisode(e)
		// By TMDB's ID: an order of the series' own (arranged) numbers its
		// specials otherwise than TMDB's season 0 does.
		ep.NameEn = english[e.ID]
		kept.Episodes = append(kept.Episodes, ep)
		images[sk+"/e"+strconv.Itoa(e.Number)] = map[string]string{"still": e.Still}
	}
	return a.Store.SetSeason(ctx, strconv.Itoa(series), kept, a.clock())
}

type matchingKey struct{}

// Matching marks ctx as the index's, matching files under its lock.
func Matching(ctx context.Context) context.Context {
	return context.WithValue(ctx, matchingKey{}, true)
}

func matching(ctx context.Context) bool {
	v, _ := ctx.Value(matchingKey{}).(bool)
	return v
}

// FetchTitle reads and keeps, now, a film's or a series' page (without its
// seasons): for a title someone opens that the catalog doesn't describe
// yet. Its images are kept too when no library has it; for those a library
// has, the next pass brings them. A title TMDB doesn't know is retired,
// but not while the index matches (Matching): retiring matches its files
// again, through the index's lock it holds; the next fetch outside it, or
// the titles' next pass, retires it.
func (a *Titles) FetchTitle(ctx context.Context, kind, tmdbID string) error {
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := a.Source()
	id, err := strconv.Atoi(tmdbID)
	if src == nil || err != nil {
		return tmdb.ErrNotFound
	}
	// One TMDB said it doesn't have, a moment ago, isn't asked again; if
	// it was while the index matched, it's retired now that it doesn't.
	missing := kind + "/" + tmdbID
	unretired := "unretired:" + missing
	if _, ok := a.recalled(missing); ok {
		if _, waits := a.recalled(unretired); waits && !matching(ctx) {
			a.forget(unretired)
			a.retired(ctx, src, kind, tmdbID)
		}
		return tmdb.ErrNotFound
	}
	images := map[string]map[string]string{}
	if _, err := a.page(ctx, src, kind, id, images); err != nil {
		if errors.Is(err, tmdb.ErrNotFound) {
			a.remember(missing, nil)
			if matching(ctx) {
				a.remember(unretired, nil)
			} else {
				a.retired(ctx, src, kind, tmdbID)
			}
		}
		return err
	}
	// One a library or a paired server has: the keeper keeps its images,
	// its seasons' with them; written here with the series' own only, they
	// would count as kept, and its seasons' wait months.
	held, err := a.Store.Held(ctx, kind, tmdbID)
	if err != nil || held {
		return err
	}
	return a.Store.SetArtwork(ctx, store.ArtworkTarget{Kind: kind, TMDB: tmdbID}, images, a.clock())
}

// TextlessSource is TMDB, asked for a title's poster without text.
type TextlessSource interface {
	TextlessPoster(ctx context.Context, kind string, tmdbID int) (string, error)
}

// FetchTextless asks TMDB, now, the text-free poster of a film or a series
// whose artwork is kept, and keeps it ("" when TMDB has none: not asked
// again). Titles whose artwork was kept before it came with their pages
// get theirs so, the first time they're shown.
func (a *Titles) FetchTextless(ctx context.Context, t store.ArtworkTarget) error {
	known, kept, err := a.Store.TextlessKnown(ctx, t)
	if err != nil || known || !kept {
		return err
	}
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src, ok := a.Source().(TextlessSource)
	id, err := strconv.Atoi(t.TMDB)
	if !ok || src == nil || err != nil {
		return nil
	}
	path, err := src.TextlessPoster(ctx, t.Kind, id)
	if errors.Is(err, tmdb.ErrNotFound) {
		path, err = "", nil
	}
	if err != nil {
		return err
	}
	return a.Store.SetTextless(ctx, t, path)
}

// specialNames fetches the English names of the specials seasons kept
// without them that a library has files of (kept before Overfin kept
// them): a file's title tells a special numbered otherwise in it than on
// TMDB (store.matchSpecials), and files are named in English. A series
// tried isn't tried again for a day; with names found, the title keys
// follow at once.
func (a *Titles) specialNames(ctx context.Context, src TitleSource) error {
	english, ok := src.(interface {
		EnglishNamesByID(ctx context.Context, seriesID, season int) (map[int]string, error)
	})
	if !ok {
		return nil
	}
	series, err := a.Store.SpecialsWithoutEnglish(ctx)
	if err != nil {
		return err
	}
	found := 0
	for _, id := range series {
		a.mu.Lock()
		tried := a.namesTried[id]
		if a.namesTried == nil {
			a.namesTried = map[string]time.Time{}
		}
		recent := !tried.IsZero() && a.clock().Sub(tried) < 24*time.Hour
		if !recent {
			a.namesTried[id] = a.clock()
		}
		a.mu.Unlock()
		n, err := strconv.Atoi(id)
		if recent || err != nil {
			continue
		}
		names, err := english.EnglishNamesByID(ctx, n, 0)
		if err != nil {
			a.Logger.Warn("catalog: specials' English names", "series", id, "err", err)
			continue
		}
		if len(names) == 0 {
			continue // the server's language is English, or TMDB has none
		}
		if err := a.Store.SetSeasonEnglishNames(ctx, id, 0, names); err != nil {
			return err
		}
		found++
		if err := a.pause(ctx); err != nil {
			return err
		}
	}
	if found == 0 {
		return nil
	}
	a.Logger.Info("catalog: specials' English names fetched", "series", found)
	return a.Store.RefreshTitleKeys(ctx)
}

// FetchSeason reads and keeps, now, one of a series' seasons: for a season
// someone browses that the catalog doesn't have yet.
func (a *Titles) FetchSeason(ctx context.Context, seriesID string, n int) error {
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := a.Source()
	id, err := strconv.Atoi(seriesID)
	if src == nil || err != nil {
		return tmdb.ErrNotFound
	}
	return a.season(ctx, src, id, n, map[string]map[string]string{})
}

// find looks for the library's films and series known only by an IMDb or
// TVDB ID on TMDB, so they get its data too.
func (a *Titles) find(ctx context.Context, src TitleSource) error {
	// Those that failed lately are left (fetchFailed, by "find:" and the
	// title's ID there), so ten that always fail at the head of the list
	// don't stop every pass before the rest.
	failed := map[string]bool{}
	a.mu.Lock()
	for k, at := range a.fetchFailed {
		if strings.HasPrefix(k, "find:") && a.clock().Sub(at) < failedFor {
			failed[k] = true
		}
	}
	a.mu.Unlock()
	todo, err := a.Store.TitlesToFind(ctx, a.clock().Add(-TitlesFresh), 200+len(failed))
	if err != nil {
		return err
	}
	found, streak := 0, 0
	for _, t := range todo {
		key := "find:" + t.Kind + "/" + t.Source + "/" + t.External
		if failed[key] {
			continue
		}
		id, err := src.Find(ctx, t.Kind, t.Source, t.External)
		switch {
		case errors.Is(err, tmdb.ErrNotFound):
			err = a.Store.SetFound(ctx, t, "", a.clock())
		case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
			return err
		case err != nil:
			// One that fails is passed over, not the pass's fetches with
			// it; ten in a row, TMDB is out of reach: the rest wait.
			a.mu.Lock()
			if a.fetchFailed == nil {
				a.fetchFailed = map[string]time.Time{}
			}
			a.fetchFailed[key] = a.clock()
			a.mu.Unlock()
			if streak++; streak == 10 {
				a.Logger.Warn("catalog: titles couldn't be found on TMDB by their IMDb or TVDB ID; tried again next time", "err", err)
				return nil
			}
			continue
		default:
			found++
			streak = 0
			err = a.Store.SetFound(ctx, t, strconv.Itoa(id), a.clock())
		}
		if err != nil {
			return err
		}
		if err := a.pause(ctx); err != nil {
			return err
		}
	}
	if found > 0 {
		a.Logger.Info("catalog: titles found on TMDB by their IMDb or TVDB ID", "titles", found)
	}
	return nil
}

func (a *Titles) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(a.Pause):
		return nil
	}
}

// FetchPerson reads and keeps, now, a person and their credits' titles:
// for a person someone opens.
func (a *Titles) FetchPerson(ctx context.Context, tmdbID string) error {
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := a.Source()
	id, err := strconv.Atoi(tmdbID)
	if src == nil || err != nil {
		return tmdb.ErrNotFound
	}
	full, err := src.Person(ctx, id)
	if err != nil {
		return err
	}
	p := store.Person{TMDB: tmdbID, Name: full.Name, Biography: full.Biography, Birthday: full.Birthday,
		Deathday: full.Deathday, Birthplace: full.Birthplace, Department: full.Department, Profile: full.Profile}
	var titles []store.Title
	for _, c := range full.Credits {
		t := c.Title
		key := store.Title{Kind: t.Kind, TMDB: strconv.Itoa(t.TMDBID), Name: t.Name, Year: t.Year, Overview: t.Overview,
			Poster: t.Poster, Backdrop: t.Backdrop, ListGenres: t.ListGenres}
		titles = append(titles, key)
		p.Credits = append(p.Credits, store.PersonCredit{Kind: t.Kind, TMDB: key.TMDB, Role: c.Role, Crew: c.Crew})
	}
	return a.Store.SetPerson(ctx, p, titles, a.clock())
}

// Search asks TMDB for films, series and people matching query, keeps the
// titles (and the people, for their photos), and fetches now the release
// of those whose isn't known yet, so whether they're out can be judged.
// peopleFirst says TMDB ranked a person above every title.
func (a *Titles) Search(ctx context.Context, query string) (_ []store.Title, _ []store.PersonHit, peopleFirst bool, err error) {
	ctx = a.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := a.Source()
	if src == nil {
		return nil, nil, false, tmdb.ErrNotFound
	}
	found, people, err := src.Search(ctx, query)
	if err != nil {
		return nil, nil, false, err
	}
	now := a.clock()
	titles := make([]store.Title, 0, len(found))
	for _, t := range found {
		titles = append(titles, store.Title{Kind: t.Kind, TMDB: strconv.Itoa(t.TMDBID), Name: t.Name, Year: t.Year,
			Overview: t.Overview, Poster: t.Poster, Backdrop: t.Backdrop, ListGenres: t.ListGenres})
	}
	if err := a.Store.PutTitles(ctx, titles, now); err != nil {
		return nil, nil, false, err
	}
	// The first ten's releases, when unknown (the rest at the ratings
	// keeper's next pass): asked of TMDB a few at a time, so a search
	// waits for the slowest, not their sum.
	var unknown []int
	for i, t := range titles {
		if i == 10 {
			break
		}
		_, _, known, err := a.Store.TitleRelease(ctx, t.Kind, t.TMDB)
		if err != nil {
			return nil, nil, false, err
		}
		if !known {
			unknown = append(unknown, i)
		}
	}
	releases := make([]*tmdb.Release, len(unknown))
	errs := make([]error, len(unknown))
	slots := make(chan struct{}, searchReleases)
	var wg sync.WaitGroup
	for j, i := range unknown {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			r, err := src.Release(ctx, titles[i].Kind, found[i].TMDBID)
			if errors.Is(err, tmdb.ErrNotFound) {
				r, err = &tmdb.Release{}, nil
			}
			releases[j], errs[j] = r, err
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, nil, false, ctx.Err()
	}
	for j, i := range unknown {
		// One release TMDB didn't give now (a timeout, a second 429)
		// doesn't fail the search: the titles were found, and the ratings
		// keeper asks it again.
		if errs[j] != nil {
			a.Logger.Info("catalog: a found title's release", "kind", titles[i].Kind, "tmdb", titles[i].TMDB, "err", errs[j])
			continue
		}
		r, t := releases[j], titles[i]
		if err := a.Store.SetTitleRatings(ctx, store.RatedTitle{Kind: t.Kind, TMDB: t.TMDB}, r.Ratings, r.Released, r.AtHome, now); err != nil {
			return nil, nil, false, err
		}
	}
	hits := make([]store.PersonHit, 0, len(people))
	for _, p := range people {
		hits = append(hits, store.PersonHit{TMDB: strconv.Itoa(p.ID), Name: p.Name, Profile: p.Profile, Department: p.Department})
		peopleFirst = peopleFirst || p.First
	}
	return titles, hits, peopleFirst, a.Store.PutPeopleHits(ctx, hits, now)
}
