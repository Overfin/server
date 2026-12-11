package tmdb

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/overfin/server/internal/textclean"
)

// Genre is one of TMDB's genres.
type Genre struct {
	ID   int
	Name string
}

// Full is everything Overfin keeps about a film or a series, from one call:
// its page, its runtime and tagline, and its images.
type Full struct {
	Details
	// Runtime is in minutes: a film's, or a series' usual episode's; 0
	// when TMDB doesn't say.
	Runtime int
	Tagline string
	// ReleaseDate is a film's release or a series' first air date,
	// YYYY-MM-DD, or "".
	ReleaseDate string
	// Rating is TMDB's users' average, 0 to 10, from Votes of them; 0 when
	// no one rated it.
	Rating float64
	Votes  int
	// Popularity is TMDB's measure of how much people look the title up
	// these days; 0 when unknown.
	Popularity float64
	// GenreIDs are its genres, as TMDB numbers them (the same in every
	// language), with their names in the language asked for.
	GenreIDs []Genre
	// Release is its certifications and release dates.
	Release *Release
	Artwork Artwork
	// Names are its other names: alternative titles and translations,
	// each once, for telling whether a file is this title.
	Names []string
	// TVDB is a series' TheTVDB ID, which Sonarr knows it by; 0 when TMDB
	// doesn't say.
	TVDB int
	// IMDb ("tt0133093") and Wikidata ("Q83495") are the other IDs TMDB
	// gives it, checked; "" when it gives none. They come with its page:
	// no request of their own.
	IMDb, Wikidata string
	// Similar are the titles of its kind TMDB recommends with it, best
	// first (its first page: 20 at most).
	Similar []Title
	// Collection is the collection a film belongs to (TMDB's series of
	// films); 0 for none, and for a series.
	Collection int
	// Keywords are TMDB's words for what it's about ("anime",
	// "christmas", "based on novel"), each once.
	Keywords []string
	// Crew are who directed and wrote a film, or created a series, the
	// job as Character: "Director", "Writer" or "Creator".
	Crew []Person
	// Studios are the companies that made it; Networks, the TV networks
	// that air a series; Countries, where it comes from (ISO 3166-1
	// alpha-2: a film's production countries, a series' origin).
	Studios, Networks, Countries []string
	// Status is a series' state: "running", "ended", "canceled" or
	// "planned"; "" for a film, or when TMDB doesn't say.
	Status string
	// SeasonCount and EpisodeCount are a series' seasons and episodes as
	// TMDB counts them (specials aside); LastAirDate, its last episode's
	// air date (YYYY-MM-DD, "" when none).
	SeasonCount, EpisodeCount int
	LastAirDate               string
	// Trailer is its trailer on YouTube or Vimeo, as a link, in the
	// language asked first; "" when TMDB lists none.
	Trailer string
}

// maxNames caps how many other names a title keeps; maxKeywords, how many
// keywords.
const (
	maxNames    = 60
	maxKeywords = 80
)

// Title returns everything about a film ("movie") or a series ("series"),
// in the client's language.
func (c *Client) Title(ctx context.Context, kind string, tmdbID int) (*Full, error) {
	k := tv(kind)
	if k == "" || !ValidID(tmdbID) {
		return nil, ErrNotFound
	}
	lang := c.language()
	var raw struct {
		rawDetails
		Runtime        int   `json:"runtime"`
		EpisodeRunTime []int `json:"episode_run_time"`
		// Who made it, where, and a series' state and size.
		CreatedBy           []rawEpPerson `json:"created_by"`
		ProductionCompanies []struct {
			Name string `json:"name"`
		} `json:"production_companies"`
		Networks []struct {
			Name string `json:"name"`
		} `json:"networks"`
		ProductionCountries []struct {
			Code string `json:"iso_3166_1"`
		} `json:"production_countries"`
		OriginCountry    []string `json:"origin_country"`
		Status           string   `json:"status"`
		NumberOfSeasons  int      `json:"number_of_seasons"`
		NumberOfEpisodes int      `json:"number_of_episodes"`
		LastAirDate      string   `json:"last_air_date"`
		Videos           struct {
			Results []rawVideo `json:"results"`
		} `json:"videos"`
		Tagline     string  `json:"tagline"`
		VoteAverage float64 `json:"vote_average"`
		VoteCount   int     `json:"vote_count"`
		Popularity  float64 `json:"popularity"`
		// A series' cast over all its seasons (credits has its latest
		// season's only).
		AggregateCredits struct {
			Cast []struct {
				ID          int    `json:"id"`
				Name        string `json:"name"`
				ProfilePath string `json:"profile_path"`
				Roles       []struct {
					Character string `json:"character"`
				} `json:"roles"`
			} `json:"cast"`
		} `json:"aggregate_credits"`
		Images struct {
			Logos   []rawImage `json:"logos"`
			Posters []rawImage `json:"posters"`
		} `json:"images"`
		// Films list their alternative titles under titles, series under
		// results.
		AlternativeTitles struct {
			Titles  []struct{ Title string } `json:"titles"`
			Results []struct{ Title string } `json:"results"`
		} `json:"alternative_titles"`
		ExternalIDs struct {
			TVDB     int    `json:"tvdb_id"`
			IMDb     string `json:"imdb_id"`
			Wikidata string `json:"wikidata_id"`
		} `json:"external_ids"`
		// Films list their keywords under keywords, series under results.
		Keywords struct {
			Keywords []struct{ Name string } `json:"keywords"`
			Results  []struct{ Name string } `json:"results"`
		} `json:"keywords"`
		BelongsToCollection *struct {
			ID int `json:"id"`
		} `json:"belongs_to_collection"`
		Recommendations struct {
			Results []rawTitle `json:"results"`
		} `json:"recommendations"`
		Translations struct {
			Translations []struct {
				Language string `json:"iso_639_1"`
				Data     struct {
					Title string `json:"title"`
					Name  string `json:"name"`
				} `json:"data"`
			} `json:"translations"`
		} `json:"translations"`
	}
	// The certifications and release dates come along: one request.
	extra := "credits,images,alternative_titles,translations,release_dates,external_ids,recommendations,keywords,videos"
	if kind == "series" {
		extra = "aggregate_credits,images,alternative_titles,translations,content_ratings,external_ids,recommendations,keywords,videos"
	}
	q := c.withLanguage(url.Values{"append_to_response": {extra}, "include_image_language": {c.imageLanguages(lang, true)},
		"include_video_language": {c.imageLanguages(lang, true)}})
	path := "/" + k + "/" + strconv.Itoa(tmdbID)
	if err := c.get(ctx, path, q, &raw); err != nil {
		return nil, err
	}
	if raw.ID != tmdbID {
		return nil, ErrUnusable
	}
	if base := c.baseLanguage(); base != "" && (raw.lacks(base) || raw.Tagline == "") {
		var b struct {
			rawTitle
			Tagline string `json:"tagline"`
		}
		if c.get(ctx, path, c.inBase(nil), &b) == nil && b.ID == tmdbID {
			raw.fill(b.rawTitle)
			raw.Tagline = cmp.Or(raw.Tagline, b.Tagline)
		}
	}
	// An unreadable name: its English one, among the translations.
	if c.inEnglish(nil) != nil && raw.unreadable() {
		for _, tr := range raw.Translations.Translations {
			if tr.Language == "en" {
				raw.english(rawTitle{Title: tr.Data.Title, Name: tr.Data.Name})
				break
			}
		}
	}
	t, ok := raw.title(kind)
	if !ok {
		return nil, ErrUnusable
	}
	var genres []string
	var genreIDs []Genre
	for _, g := range raw.Genres {
		genres = append(genres, g.Name)
		if g.ID > 0 {
			genreIDs = append(genreIDs, Genre{ID: g.ID, Name: textclean.Plain(g.Name, 64)})
		}
	}
	var cast []Person
	for _, p := range raw.Credits.Cast {
		cast = append(cast, Person{ID: p.ID, Name: p.Name, Character: p.Character, Profile: p.ProfilePath})
	}
	for _, p := range raw.AggregateCredits.Cast {
		person := Person{ID: p.ID, Name: p.Name, Profile: p.ProfilePath}
		if len(p.Roles) > 0 {
			person.Character = p.Roles[0].Character // the role they played most
		}
		cast = append(cast, person)
	}
	var seasons []Season
	for _, s := range raw.Seasons {
		seasons = append(seasons, Season{Number: s.SeasonNumber, Name: s.Name, EpisodeCount: s.EpisodeCount, AirDate: date(s.AirDate)})
	}
	out := &Full{Details: *MakeDetails(t, genres, cast, seasons), Tagline: textclean.Plain(raw.Tagline, 300),
		Release: raw.release(kind)}
	out.ReleaseDate = date(raw.ReleaseDate)
	if kind == "series" {
		out.ReleaseDate = date(raw.FirstAirDate)
	}
	if raw.VoteAverage > 0 && raw.VoteAverage <= 10 && raw.VoteCount > 0 {
		out.Rating, out.Votes = raw.VoteAverage, raw.VoteCount
	}
	if raw.Popularity > 0 && raw.Popularity < 1e7 {
		out.Popularity = raw.Popularity
	}
	out.GenreIDs = genreIDs
	if kind == "series" && raw.ExternalIDs.TVDB > 0 && raw.ExternalIDs.TVDB < 1e9 {
		out.TVDB = raw.ExternalIDs.TVDB
	}
	if IMDbID.MatchString(raw.ExternalIDs.IMDb) {
		out.IMDb = raw.ExternalIDs.IMDb
	}
	if wikidataID.MatchString(raw.ExternalIDs.Wikidata) {
		out.Wikidata = raw.ExternalIDs.Wikidata
	}
	if kind == "movie" && raw.BelongsToCollection != nil && ValidID(raw.BelongsToCollection.ID) {
		out.Collection = raw.BelongsToCollection.ID
	}
	runtime := raw.Runtime
	if kind == "series" && len(raw.EpisodeRunTime) > 0 {
		runtime = raw.EpisodeRunTime[0]
	}
	if runtime > 0 && runtime < 10_000 {
		out.Runtime = runtime
	}
	seen := map[string]bool{t.Name: true, t.OriginalName: true}
	add := func(name string) {
		name = textclean.Plain(name, 300)
		if name != "" && !seen[name] && len(out.Names) < maxNames {
			seen[name] = true
			out.Names = append(out.Names, name)
		}
	}
	for _, a := range append(raw.AlternativeTitles.Titles, raw.AlternativeTitles.Results...) {
		add(a.Title)
	}
	for _, tr := range raw.Translations.Translations {
		add(tr.Data.Title)
		add(tr.Data.Name)
	}
	keywords := map[string]bool{}
	for _, kw := range append(raw.Keywords.Keywords, raw.Keywords.Results...) {
		name := textclean.Plain(kw.Name, 100)
		if name != "" && !keywords[strings.ToLower(name)] && len(out.Keywords) < maxKeywords {
			keywords[strings.ToLower(name)] = true
			out.Keywords = append(out.Keywords, name)
		}
	}
	out.Crew = people(raw.Credits.Crew, true)
	for _, p := range people(raw.CreatedBy, false) {
		p.Character = "Creator"
		out.Crew = append(out.Crew, p)
	}
	for _, co := range raw.ProductionCompanies {
		out.Studios = addName(out.Studios, co.Name)
	}
	for _, n := range raw.Networks {
		out.Networks = addName(out.Networks, n.Name)
	}
	countries := raw.OriginCountry
	if kind == "movie" {
		countries = nil
		for _, pc := range raw.ProductionCountries {
			countries = append(countries, pc.Code)
		}
	}
	for _, cc := range countries {
		if countryCode.MatchString(cc) && !slices.Contains(out.Countries, cc) && len(out.Countries) < maxMakers {
			out.Countries = append(out.Countries, cc)
		}
	}
	if kind == "series" {
		out.Status = seriesStatus(raw.Status)
		if raw.NumberOfSeasons > 0 && raw.NumberOfSeasons < 10_000 {
			out.SeasonCount = raw.NumberOfSeasons
		}
		if raw.NumberOfEpisodes > 0 && raw.NumberOfEpisodes < 1_000_000 {
			out.EpisodeCount = raw.NumberOfEpisodes
		}
		out.LastAirDate = date(raw.LastAirDate)
	}
	out.Trailer = trailer(raw.Videos.Results, lang)
	// The poster TMDB picks for the language, else the best one listed.
	// Its logo: in the languages asked for, else in its original
	// language, from those images when they hold it (English, always
	// asked for here), else asked for apart. A failure leaves it without:
	// its name is shown, until next time.
	out.Artwork = Artwork{Poster: t.Poster, Backdrop: t.Backdrop,
		Logo: pickLogo(raw.Images.Logos, lang, append(c.languages(), t.Language)...)}
	out.Artwork.Textless = pickTextless(raw.Images.Posters)
	if out.Artwork.Logo == "" {
		out.Artwork.Logo, _ = c.originalLogo(ctx, path, lang, t.Language, true)
	}
	if out.Artwork.Poster == "" {
		out.Artwork.Poster = pick(raw.Images.Posters, lang)
	}
	// Similar titles, named like any list (in a regional language, what
	// its translation lacks from the language alone).
	raw.Recommendations.Results = listed(raw.Recommendations.Results)
	recs := make([]*rawTitle, 0, len(raw.Recommendations.Results))
	for i := range raw.Recommendations.Results {
		recs = append(recs, &raw.Recommendations.Results[i])
	}
	c.fillTitles(ctx, path+"/recommendations", nil, recs)
	for _, r := range recs {
		if s, ok := r.title(kind); ok && s.TMDBID != tmdbID {
			out.Similar = append(out.Similar, s)
		}
	}
	return out, nil
}

// SeasonFull is a season of a series: its name, overview, air date and
// poster, and its episodes.
type SeasonFull struct {
	Number   int
	Name     string
	Overview string
	AirDate  string // YYYY-MM-DD, or ""
	Poster   string
	Episodes []Episode
}

// Episode is one episode of a season, in plain text.
type Episode struct {
	ID       int // TMDB's own: stays when TMDB or an order renumbers it
	Number   int
	Name     string
	Overview string
	AirDate  string // YYYY-MM-DD, or ""
	Runtime  int    // minutes, 0 when TMDB doesn't say
	Still    string
	// Rating and Votes are TMDB users' score of the episode (0 and 0 when
	// it has none); Guests, its guest stars; Crew, who directed and wrote
	// it (Character holds the job: "Director" or "Writer").
	Rating float64
	Votes  int
	Guests []Person
	Crew   []Person
}

// dateOnly is what a TMDB date looks like.
var dateOnly = regexp.MustCompile(`^[12][0-9]{3}-[01][0-9]-[0-3][0-9]$`)

func date(s string) string {
	if dateOnly.MatchString(s) {
		return s
	}
	return ""
}

// Season returns one season of a series, with its episodes, in the
// client's language.
func (c *Client) Season(ctx context.Context, seriesID, season int) (*SeasonFull, error) {
	if !ValidID(seriesID) || season < 0 || season > 1000 {
		return nil, ErrNotFound
	}
	var raw rawSeason
	path := "/tv/" + strconv.Itoa(seriesID) + "/season/" + strconv.Itoa(season)
	if err := c.get(ctx, path, c.withLanguage(nil), &raw); err != nil {
		return nil, err
	}
	if base := c.baseLanguage(); base != "" && raw.lacks() {
		var b rawSeason
		if c.get(ctx, path, c.inBase(nil), &b) == nil {
			raw.fill(b)
		}
	}
	return raw.full(season)
}

// seasonsPerRequest is how many seasons one request bundles: TMDB takes
// twenty, and ten keeps a long series' answer well within maxResponse.
const seasonsPerRequest = 10

// Seasons returns several of a series' seasons with their episodes, in the
// client's language, a few per request; a season TMDB doesn't have is
// left out.
func (c *Client) Seasons(ctx context.Context, seriesID int, seasons []int) (map[int]*SeasonFull, error) {
	if !ValidID(seriesID) {
		return nil, ErrNotFound
	}
	out := map[int]*SeasonFull{}
	one := func(batch []int) error {
		var parts []string
		for _, n := range batch {
			if n >= 0 && n <= 1000 {
				parts = append(parts, "season/"+strconv.Itoa(n))
			}
		}
		if len(parts) == 0 {
			return nil
		}
		var raw map[string]json.RawMessage
		q := c.withLanguage(url.Values{"append_to_response": {strings.Join(parts, ",")}})
		if err := c.get(ctx, "/tv/"+strconv.Itoa(seriesID), q, &raw); err != nil {
			return err
		}
		got := map[int]*rawSeason{}
		lacking := false
		for _, n := range batch {
			msg, ok := raw["season/"+strconv.Itoa(n)]
			if !ok {
				continue
			}
			var rs rawSeason
			if err := json.Unmarshal(msg, &rs); err != nil {
				return err
			}
			got[n] = &rs
			lacking = lacking || rs.lacks()
		}
		// What the region's translation lacks, from the language alone.
		var inBase map[string]json.RawMessage
		if lacking && c.baseLanguage() != "" && c.get(ctx, "/tv/"+strconv.Itoa(seriesID), c.inBase(q), &inBase) == nil {
			for n, rs := range got {
				var b rawSeason
				if msg, ok := inBase["season/"+strconv.Itoa(n)]; ok && json.Unmarshal(msg, &b) == nil {
					rs.fill(b)
				}
			}
		}
		for _, n := range batch {
			rs, ok := got[n]
			if !ok {
				continue
			}
			if se, err := rs.full(n); err == nil {
				out[n] = se
			}
		}
		return nil
	}
	// A batch whose answer is past maxResponse (a long daily show's): in
	// halves, down to a season a request, rather than failing every pass.
	var fetch func(batch []int) error
	fetch = func(batch []int) error {
		err := one(batch)
		if errors.Is(err, errTooLarge) && len(batch) > 1 {
			half := len(batch) / 2
			if err := fetch(batch[:half]); err != nil {
				return err
			}
			return fetch(batch[half:])
		}
		return err
	}
	for start := 0; start < len(seasons); start += seasonsPerRequest {
		if err := fetch(seasons[start:min(start+seasonsPerRequest, len(seasons))]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// rawSeason is a season as TMDB sends it.
type rawSeason struct {
	SeasonNumber *int         `json:"season_number"`
	Name         string       `json:"name"`
	Overview     string       `json:"overview"`
	AirDate      string       `json:"air_date"`
	PosterPath   string       `json:"poster_path"`
	Episodes     []rawEpisode `json:"episodes"`
}

// rawEpisode is one of a season's episodes as TMDB sends it.
type rawEpisode struct {
	ID            int           `json:"id"`
	EpisodeNumber int           `json:"episode_number"`
	Name          string        `json:"name"`
	Overview      string        `json:"overview"`
	AirDate       string        `json:"air_date"`
	Runtime       int           `json:"runtime"`
	StillPath     string        `json:"still_path"`
	VoteAverage   float64       `json:"vote_average"`
	VoteCount     int           `json:"vote_count"`
	GuestStars    []rawEpPerson `json:"guest_stars"`
	Crew          []rawEpPerson `json:"crew"`
}

// rawEpPerson is a guest star or a crew member of an episode.
type rawEpPerson struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Character   string `json:"character"`
	Job         string `json:"job"`
	ProfilePath string `json:"profile_path"`
}

// episodePeople are at most this many guests, and this many of its crew.
const episodePeople = 20

// people cleans an episode's guests (with their character) or crew (only
// those who directed or wrote it, the job as Character).
func people(raw []rawEpPerson, crew bool) []Person {
	var out []Person
	seen := map[string]bool{}
	for _, p := range raw {
		role := p.Character
		if crew {
			switch p.Job {
			case "Director":
			case "Writer", "Screenplay", "Teleplay", "Story":
				p.Job = "Writer"
			default:
				continue
			}
			role = p.Job
		}
		name := textclean.Plain(p.Name, 200)
		if name == "" || seen[name+"|"+role] || len(out) == episodePeople {
			continue
		}
		seen[name+"|"+role] = true
		person := Person{Name: name, Character: textclean.Plain(role, 200)}
		if ValidID(p.ID) {
			person.ID = p.ID
		}
		if imagePath.MatchString(p.ProfilePath) {
			person.Profile = p.ProfilePath
		}
		out = append(out, person)
	}
	return out
}

// lacks says whether a season, in a regional language, came without some
// of that region's translation: no overview, its own or an episode's.
func (raw rawSeason) lacks() bool {
	return raw.Overview == "" || slices.ContainsFunc(raw.Episodes, func(e rawEpisode) bool { return e.Overview == "" })
}

// fill takes what the region's translation lacked from the language's: an
// episode without an overview takes the language's name too, since TMDB
// then names it by its number.
func (raw *rawSeason) fill(b rawSeason) {
	raw.Overview = cmp.Or(raw.Overview, b.Overview)
	byNumber := map[int]rawEpisode{}
	for _, e := range b.Episodes {
		byNumber[e.EpisodeNumber] = e
	}
	for i, e := range raw.Episodes {
		if be, ok := byNumber[e.EpisodeNumber]; ok && e.Overview == "" && be.Overview != "" {
			raw.Episodes[i].Name = cmp.Or(be.Name, e.Name)
			raw.Episodes[i].Overview = be.Overview
		}
	}
}

// full checks a season and keeps what Overfin uses of it.
func (raw rawSeason) full(season int) (*SeasonFull, error) {
	if raw.SeasonNumber != nil && *raw.SeasonNumber != season {
		return nil, ErrNotFound
	}
	out := &SeasonFull{Number: season, Name: textclean.Plain(raw.Name, 120), Overview: textclean.Plain(raw.Overview, 2000),
		AirDate: date(raw.AirDate)}
	if imagePath.MatchString(raw.PosterPath) {
		out.Poster = raw.PosterPath
	}
	seen := map[int]bool{}
	for _, e := range raw.Episodes {
		if e.EpisodeNumber < 0 || e.EpisodeNumber > 10_000 || seen[e.EpisodeNumber] || len(out.Episodes) == 2000 {
			continue
		}
		seen[e.EpisodeNumber] = true
		ep := Episode{ID: e.ID, Number: e.EpisodeNumber, Name: textclean.Plain(e.Name, 300), Overview: textclean.Plain(e.Overview, 2000),
			AirDate: date(e.AirDate)}
		if e.Runtime > 0 && e.Runtime < 10_000 {
			ep.Runtime = e.Runtime
		}
		if imagePath.MatchString(e.StillPath) {
			ep.Still = e.StillPath
		}
		if e.VoteAverage > 0 && e.VoteAverage <= 10 && e.VoteCount > 0 {
			ep.Rating, ep.Votes = e.VoteAverage, e.VoteCount
		}
		ep.Guests, ep.Crew = people(e.GuestStars, false), people(e.Crew, true)
		out.Episodes = append(out.Episodes, ep)
	}
	return out, nil
}

// Find returns the TMDB ID of the film ("movie") or the series ("series")
// an IMDb ("imdb") or TVDB ("tvdb") ID names; ErrNotFound when TMDB knows
// none.
func (c *Client) Find(ctx context.Context, kind, source, id string) (int, error) {
	param := map[string]string{"imdb": "imdb_id", "tvdb": "tvdb_id"}[source]
	if param == "" || !externalID.MatchString(id) || (kind != "movie" && kind != "series") {
		return 0, ErrNotFound
	}
	var raw struct {
		MovieResults []struct{ ID int } `json:"movie_results"`
		TVResults    []struct{ ID int } `json:"tv_results"`
	}
	if err := c.get(ctx, "/find/"+id, url.Values{"external_source": {param}}, &raw); err != nil {
		return 0, err
	}
	results := raw.MovieResults
	if kind == "series" {
		results = raw.TVResults
	}
	if len(results) == 0 || !ValidID(results[0].ID) {
		return 0, ErrNotFound
	}
	return results[0].ID, nil
}

// Named is something an IMDb or TVDB ID names on TMDB: a film ("movie"),
// a series ("series") or an episode ("episode", of the series TMDB). An
// episode's Episode is TMDB's ID of it, Season and Number where TMDB's
// own order puts it.
type Named struct {
	Kind           string
	TMDB           int
	Episode        int
	Season, Number int
}

// FindAll returns everything an IMDb ("imdb") or TVDB ("tvdb") ID names on
// TMDB, in one request: films, series and episodes (an ID may name more
// than one, TVDB's IDs of series and episodes being apart). None, and no
// error, when TMDB knows nothing of it.
func (c *Client) FindAll(ctx context.Context, source, id string) ([]Named, error) {
	param := map[string]string{"imdb": "imdb_id", "tvdb": "tvdb_id"}[source]
	if param == "" || !externalID.MatchString(id) {
		return nil, ErrNotFound
	}
	var raw struct {
		MovieResults   []struct{ ID int } `json:"movie_results"`
		TVResults      []struct{ ID int } `json:"tv_results"`
		EpisodeResults []struct {
			ID            int `json:"id"`
			ShowID        int `json:"show_id"`
			SeasonNumber  int `json:"season_number"`
			EpisodeNumber int `json:"episode_number"`
		} `json:"tv_episode_results"`
	}
	if err := c.get(ctx, "/find/"+id, url.Values{"external_source": {param}}, &raw); err != nil {
		return nil, err
	}
	var out []Named
	for _, r := range raw.MovieResults {
		if ValidID(r.ID) && len(out) < 5 {
			out = append(out, Named{Kind: "movie", TMDB: r.ID})
		}
	}
	for _, r := range raw.TVResults {
		if ValidID(r.ID) && len(out) < 5 {
			out = append(out, Named{Kind: "series", TMDB: r.ID})
		}
	}
	for _, r := range raw.EpisodeResults {
		if ValidID(r.ID) && ValidID(r.ShowID) && r.SeasonNumber >= 0 && r.SeasonNumber <= 1000 &&
			r.EpisodeNumber >= 0 && r.EpisodeNumber <= 100000 && len(out) < 5 {
			out = append(out, Named{Kind: "episode", TMDB: r.ShowID, Episode: r.ID, Season: r.SeasonNumber, Number: r.EpisodeNumber})
		}
	}
	return out, nil
}

// externalID is what an IMDb or a TVDB ID looks like.
var externalID = regexp.MustCompile(`^(tt)?[0-9]{1,12}$`)

// IMDbID is what an IMDb title's ID looks like; wikidataID, a Wikidata
// item's.
var (
	IMDbID     = regexp.MustCompile(`^tt[0-9]{7,10}$`)
	wikidataID = regexp.MustCompile(`^Q[0-9]{1,12}$`)
)

// EpisodeIMDb returns the IMDb ID TMDB gives an episode, by its numbers in
// TMDB's own order; "" when it gives none. TMDB has no way to ask for many
// episodes at once: one request each.
func (c *Client) EpisodeIMDb(ctx context.Context, seriesID, season, episode int) (string, error) {
	if !ValidID(seriesID) || season < 0 || season > 1000 || episode < 0 || episode > 100000 {
		return "", ErrNotFound
	}
	var raw struct {
		IMDb string `json:"imdb_id"`
	}
	path := "/tv/" + strconv.Itoa(seriesID) + "/season/" + strconv.Itoa(season) + "/episode/" + strconv.Itoa(episode) + "/external_ids"
	if err := c.get(ctx, path, nil, &raw); err != nil {
		return "", err
	}
	if !IMDbID.MatchString(raw.IMDb) {
		return "", nil
	}
	return raw.IMDb, nil
}

// PersonFull is a person, as TMDB has them: who they are, and the films
// and series they're credited in.
type PersonFull struct {
	ID         int
	Name       string
	Biography  string
	Birthday   string // YYYY-MM-DD, or ""
	Deathday   string
	Birthplace string
	Profile    string // a TMDB image path, or ""
	// Department is what they're known for: Acting, Directing…
	Department string
	Credits    []Credit
}

// Credit is one of a person's films or series, and what they did in it.
type Credit struct {
	Title Title
	// Role is their character, or their job behind the camera.
	Role string
	// Crew: a job behind the camera, not a part.
	Crew bool
}

// Person returns a person, with their films' and series' credits, in the
// client's language.
func (c *Client) Person(ctx context.Context, id int) (*PersonFull, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	type credit struct {
		rawTitle
		Character string `json:"character"`
		Job       string `json:"job"`
	}
	var raw struct {
		ID                 int    `json:"id"`
		Name               string `json:"name"`
		Biography          string `json:"biography"`
		Birthday           string `json:"birthday"`
		Deathday           string `json:"deathday"`
		PlaceOfBirth       string `json:"place_of_birth"`
		ProfilePath        string `json:"profile_path"`
		KnownForDepartment string `json:"known_for_department"`
		CombinedCredits    struct {
			Cast []credit `json:"cast"`
			Crew []credit `json:"crew"`
		} `json:"combined_credits"`
	}
	q := c.withLanguage(url.Values{"append_to_response": {"combined_credits"}})
	if err := c.get(ctx, "/person/"+strconv.Itoa(id), q, &raw); err != nil {
		return nil, err
	}
	if raw.ID != id {
		return nil, ErrNotFound
	}
	out := &PersonFull{ID: id, Name: textclean.Plain(raw.Name, 300), Biography: textclean.Plain(raw.Biography, 5000),
		Birthday: date(raw.Birthday), Deathday: date(raw.Deathday), Birthplace: textclean.Plain(raw.PlaceOfBirth, 200),
		Department: textclean.Plain(raw.KnownForDepartment, 60)}
	if out.Name == "" {
		return nil, ErrNotFound
	}
	if imagePath.MatchString(raw.ProfilePath) {
		out.Profile = raw.ProfilePath
	}
	add := func(cr credit, crew bool) {
		kind := map[string]string{"movie": "movie", "tv": "series"}[cr.MediaType]
		if kind == "" || len(out.Credits) == maxCredits {
			return
		}
		t, ok := cr.title(kind)
		if !ok {
			return
		}
		role := cr.Character
		if crew {
			role = cr.Job
		}
		out.Credits = append(out.Credits, Credit{Title: t, Role: textclean.Plain(role, 120), Crew: crew})
	}
	for _, cr := range raw.CombinedCredits.Cast {
		add(cr, false)
	}
	for _, cr := range raw.CombinedCredits.Crew {
		add(cr, true)
	}
	return out, nil
}

// maxCredits bounds a person's credits.
const maxCredits = 500

// PersonHit is a person a search found.
type PersonHit struct {
	ID         int
	Name       string
	Profile    string // a TMDB image path, or ""
	Department string
	// First: TMDB ranked them above every title.
	First bool
}

// Found is a title a search found, with how much TMDB's users know it:
// its popularity, and how many voted on it.
type Found struct {
	Title
	Popularity float64
	Votes      int
}

// SearchKind finds films ("movie") or series ("series") whose names match
// query, in TMDB's order of relevance and the client's language (its
// first page): from year only, when year isn't 0 (a series' first year).
func (c *Client) SearchKind(ctx context.Context, kind, query string, year int) ([]Found, error) {
	k := tv(kind)
	if k == "" || strings.TrimSpace(query) == "" || year < 0 || year > 9999 {
		return nil, ErrNotFound
	}
	q := c.withLanguage(url.Values{"query": {query}, "include_adult": {"false"}})
	if year > 0 {
		if kind == "movie" {
			q.Set("year", strconv.Itoa(year))
		} else {
			q.Set("first_air_date_year", strconv.Itoa(year))
		}
	}
	var raw struct {
		Results []rawTitle `json:"results"`
	}
	if err := c.get(ctx, "/search/"+k, q, &raw); err != nil {
		return nil, err
	}
	raw.Results = listed(raw.Results)
	var out []Found
	for _, r := range raw.Results {
		if t, ok := r.title(kind); ok {
			out = append(out, Found{Title: t, Popularity: max(r.Popularity, 0), Votes: max(r.VoteCount, 0)})
		}
	}
	return out, nil
}

// Search finds films, series and people whose names match query, in
// TMDB's order of relevance, in the client's language (its first page).
func (c *Client) Search(ctx context.Context, query string) ([]Title, []PersonHit, error) {
	var raw struct {
		Results []struct {
			rawTitle
			ProfilePath        string `json:"profile_path"`
			KnownForDepartment string `json:"known_for_department"`
		} `json:"results"`
	}
	q := c.withLanguage(url.Values{"query": {query}, "include_adult": {"false"}})
	if err := c.get(ctx, "/search/multi", q, &raw); err != nil {
		return nil, nil, err
	}
	raw.Results = listed(raw.Results)
	var found []*rawTitle
	for i := range raw.Results {
		if r := &raw.Results[i]; r.MediaType == "movie" || r.MediaType == "tv" {
			found = append(found, &r.rawTitle)
		}
	}
	c.fillTitles(ctx, "/search/multi", q, found)
	var titles []Title
	var people []PersonHit
	for i, r := range raw.Results {
		switch r.MediaType {
		case "movie", "tv":
			kind := map[string]string{"movie": "movie", "tv": "series"}[r.MediaType]
			if t, ok := r.title(kind); ok {
				titles = append(titles, t)
			}
		case "person":
			p := PersonHit{ID: r.ID, Name: textclean.Plain(r.Name, 300), Department: textclean.Plain(r.KnownForDepartment, 60),
				First: i == 0}
			if imagePath.MatchString(r.ProfilePath) {
				p.Profile = r.ProfilePath
			}
			if ValidID(p.ID) && p.Name != "" {
				people = append(people, p)
			}
		}
	}
	return titles, people, nil
}

// maxMakers caps how many studios, networks and countries a title keeps.
const maxMakers = 8

// countryCode is what an ISO 3166-1 alpha-2 code looks like.
var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// addName adds a company's or a network's name, in plain text, once.
func addName(names []string, name string) []string {
	name = textclean.Plain(name, 200)
	if name == "" || slices.Contains(names, name) || len(names) == maxMakers {
		return names
	}
	return append(names, name)
}

// seriesStatus is TMDB's state of a series, in Overfin's words.
func seriesStatus(s string) string {
	switch s {
	case "Returning Series", "In Production":
		return "running"
	case "Ended":
		return "ended"
	case "Canceled":
		return "canceled"
	case "Planned", "Pilot":
		return "planned"
	}
	return ""
}

// rawVideo is one of a title's videos, as TMDB lists them.
type rawVideo struct {
	Language string `json:"iso_639_1"`
	Key      string `json:"key"`
	Site     string `json:"site"`
	Type     string `json:"type"`
	Official bool   `json:"official"`
}

// youTubeKey and vimeoKey are what their videos' IDs look like.
var (
	youTubeKey = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	vimeoKey   = regexp.MustCompile(`^[0-9]{1,12}$`)
)

// trailer picks a title's trailer, as a link: one in the language asked
// first, then in English, then in any; at each, a trailer before a teaser,
// an official one first; "" when there's none on YouTube or Vimeo.
func trailer(videos []rawVideo, lang string) string {
	lang, _, _ = strings.Cut(lang, "-")
	if lang == "" {
		lang = "en"
	}
	best, bestRank := "", -1
	for _, v := range videos {
		var link string
		switch {
		case v.Site == "YouTube" && youTubeKey.MatchString(v.Key):
			link = "https://www.youtube.com/watch?v=" + v.Key
		case v.Site == "Vimeo" && vimeoKey.MatchString(v.Key):
			link = "https://vimeo.com/" + v.Key
		default:
			continue
		}
		rank := 0
		switch v.Type {
		case "Trailer":
			rank += 4
		case "Teaser":
			rank += 2
		default:
			continue
		}
		switch v.Language {
		case lang:
			rank += 16
		case "en":
			rank += 8
		}
		if v.Official {
			rank++
		}
		if rank > bestRank {
			best, bestRank = link, rank
		}
	}
	return best
}
