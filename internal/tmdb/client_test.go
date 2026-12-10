package tmdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// testToken looks like a read access token.
const testToken = "eyJhbGciOiJIUzI1NiJ9.eyJ0ZXN0Ijp0cnVlfQ.test-signature-for-overfin"

func fakeTMDB(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken || strings.Contains(r.URL.RawQuery, testToken) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/3/trending/movie/week":
			io.WriteString(w, `{"page":1,"total_pages":900,"results":[
				{"id":949,"media_type":"movie","title":"Heat <b>!</b>","release_date":"1995-12-15","poster_path":"/abcdefgh1.jpg"},
				{"id":100,"media_type":"movie","title":"Bad","poster_path":"../../etc/passwd"},
				{"id":1399,"media_type":"tv","name":"A series"}]}`)
		case "/3/movie/949/recommendations":
			io.WriteString(w, `{"page":1,"total_pages":3,"results":[{"id":680,"title":"Pulp Fiction"},{"id":1399,"media_type":"tv","name":"A series"}]}`)
		case "/3/discover/tv":
			q := r.URL.Query()
			if q.Has("air_date.gte") {
				// Popular series: started in the last five years, an
				// episode in the last one.
				now := time.Now().UTC()
				if q.Get("first_air_date.gte") != now.AddDate(-5, 0, 0).Format(time.DateOnly) ||
					q.Get("air_date.gte") != now.AddDate(-1, 0, 0).Format(time.DateOnly) || q.Get("sort_by") != "popularity.desc" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				io.WriteString(w, `{"page":1,"total_pages":40,"results":[{"id":1399,"name":"Reacher","first_air_date":"2022-02-03"}]}`)
				return
			}
			if q.Has("first_air_date.gte") {
				// Upcoming series: those starting today (UTC) or later.
				if q.Get("first_air_date.gte") != time.Now().UTC().Format(time.DateOnly) || q.Get("sort_by") != "popularity.desc" || q.Get("page") != "2" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				io.WriteString(w, `{"page":2,"total_pages":2,"results":[{"id":1399,"name":"Thrones","first_air_date":"2011-04-17"}]}`)
				return
			}
			if q.Get("with_genres") != "18" || q.Get("sort_by") != "popularity.desc" || q.Get("vote_count.gte") != "50" || q.Get("page") != "2" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"page":2,"total_pages":2,"results":[{"id":1399,"name":"Thrones","genre_ids":[18,-1,10765]}]}`)
		case "/3/genre/tv/list":
			if r.URL.Query().Get("language") != "en" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"genres":[{"id":10767,"name":"Talk"},{"id":18,"name":"Drama"},{"id":0,"name":"Bad"},{"id":5,"name":""}]}`)
		case "/3/movie/949":
			// Its page (with its cast), or its release alone.
			if a := r.URL.Query().Get("append_to_response"); a != "credits,release_dates" && a != "release_dates" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"id":949,"title":"Heat","genres":[{"name":"Crime"}],
				"credits":{"cast":[{"name":"Al Pacino","character":"Hanna"}]},
				"release_dates":{"results":[{"iso_3166_1":"US","release_dates":[{"certification":"R","type":1,"release_date":"1995-11-01T00:00:00.000Z"},
					{"certification":"","type":3,"release_date":"1995-12-15T00:00:00.000Z"},{"certification":"R","type":4,"release_date":"1996-06-04T00:00:00.000Z"}]},
					{"iso_3166_1":"FR","release_dates":[{"certification":"12","type":5,"release_date":"1996-05-20T00:00:00.000Z"}]},
					{"iso_3166_1":"bad","release_dates":[{"certification":"X","type":3,"release_date":"soon"}]}]}}`)
		case "/3/tv/1399":
			if r.URL.Query().Get("append_to_response") == "season/1,season/2,season/3" {
				// Seasons bundled: TMDB has no season 3.
				io.WriteString(w, `{"id":1399,"name":"Thrones",
					"season/1":{"season_number":1,"name":"Saison 1","episodes":[{"episode_number":1,"name":"L'hiver vient"}]},
					"season/2":{"season_number":2,"name":"Saison 2","episodes":[{"episode_number":1,"name":"Le Nord"},{"episode_number":2,"name":"La nuit"}]}}`)
				return
			}
			io.WriteString(w, `{"id":1399,"name":"Thrones","first_air_date":"2011-04-17","seasons":[{"season_number":1,"name":"Season 1","episode_count":10,"air_date":"2011-04-17"}],
				"content_ratings":{"results":[{"iso_3166_1":"US","rating":"TV-MA"}]}}`)
		case "/3/movie/550":
			if r.URL.Query().Get("append_to_response") != "credits,images,alternative_titles,translations,release_dates,external_ids,recommendations,keywords,videos" || r.URL.Query().Get("language") != "fr" ||
				r.URL.Query().Get("include_image_language") != "fr,null,en" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"id":550,"title":"Fight Club","release_date":"1999-10-15","runtime":139,"tagline":"Mischief.","vote_average":8.4,"vote_count":31000,
				"original_title":"Fight Club","original_language":"en","external_ids":{"imdb_id":"tt0137523","wikidata_id":"Q190050"},
				"alternative_titles":{"titles":[{"title":"El club de la lucha"},{"title":"Fight Club"}]},
				"translations":{"translations":[{"data":{"title":"Club <i>de</i> combat"}},{"data":{"title":""}}]},
				"overview":"An insomniac.","genres":[{"name":"Drame"}],
				"keywords":{"keywords":[{"name":"based on novel"},{"name":"Based On Novel"},{"name":"<b>fight</b>"},{"name":""}]},
				"credits":{"cast":[{"id":819,"name":"Edward Norton","character":"Narrator","profile_path":"/norton1234.jpg"}]},
				"poster_path":"/posterfr12.jpg","backdrop_path":"/backdrop12.jpg",
				"release_dates":{"results":[{"iso_3166_1":"CA","release_dates":[{"certification":"18A","type":3,"release_date":"1999-10-15T00:00:00.000Z"}]}]},
				"images":{"logos":[{"file_path":"/logoen1234.png","iso_639_1":"en"},{"file_path":"/logofr1234.png","iso_639_1":"fr"},
					{"file_path":"/logo.svg","iso_639_1":"fr"}]}}`)
		case "/3/person/1245":
			io.WriteString(w, `{"id":1245,"name":"Scarlett <b>Johansson</b>","biography":"Actrice.","birthday":"1984-11-22",
				"place_of_birth":"New York","profile_path":"/scarlett123.jpg","known_for_department":"Acting",
				"combined_credits":{"cast":[{"id":1726,"media_type":"movie","title":"Iron Man 2","release_date":"2010-04-28","character":"Natasha"},
					{"id":9,"media_type":"tv","name":"SNL","first_air_date":"1975-10-11","character":"Host"},
					{"id":3,"media_type":"person","name":"?"}],
					"crew":[{"id":5,"media_type":"movie","title":"North Star","release_date":"2025-01-01","job":"Director"}]}}`)
		case "/3/search/multi":
			if r.URL.Query().Get("query") != "evasion" || r.URL.Query().Get("include_adult") != "false" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"results":[{"id":1,"media_type":"movie","title":"Évasion","release_date":"2013-10-18"},
				{"id":2,"media_type":"tv","name":"Prison Break","first_air_date":"2005-08-29"},
				{"id":3,"media_type":"person","name":"Sly","profile_path":"/sly1234567.jpg","known_for_department":"Acting"},
				{"id":4,"media_type":"collection","name":"?"}]}`)
		case "/3/find/tt0944947":
			if r.URL.Query().Get("external_source") != "imdb_id" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"movie_results":[],"tv_results":[{"id":1399,"name":"Le Trône de fer","first_air_date":"2011-04-17",
				"poster_path":"/gotposter1.jpg","genre_ids":[18]}]}`)
		case "/3/find/tt1480055":
			io.WriteString(w, `{"movie_results":[],"tv_results":[{"id":-1}],"tv_episode_results":[{"id":63056,"show_id":1399,
				"season_number":1,"episode_number":1,"name":"Winter Is Coming"},{"id":5,"show_id":0}]}`)
		case "/3/find/81189":
			if r.URL.Query().Get("external_source") != "tvdb_id" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"movie_results":[],"tv_results":[{"id":1396}],"tv_episode_results":[]}`)
		case "/3/find/tt0000404":
			io.WriteString(w, `{"movie_results":[],"tv_results":[],"tv_episode_results":[]}`)
		case "/3/tv/1400":
			if r.URL.Query().Get("append_to_response") != "aggregate_credits,images,alternative_titles,translations,content_ratings,external_ids,recommendations,keywords,videos" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"id":1400,"name":"Seinfeld","first_air_date":"1989-07-05","original_name":"Seinfeld","original_language":"english",
				"alternative_titles":{"results":[{"title":"Les Seinfeld"}]},"translations":{"translations":[{"data":{"name":"Seinfeld"}}]},
				"credits":{"cast":[]},"external_ids":{"tvdb_id":79169,"imdb_id":"tt0098904; DROP","wikidata_id":"Q23733"},"keywords":{"results":[{"name":"sitcom"}]},
				"aggregate_credits":{"cast":[{"name":"Jerry Seinfeld","profile_path":"/jerry12345.jpg","roles":[{"character":"Jerry"}]},
					{"name":"Guest","roles":[]}]}}`)
		case "/3/tv/1399/season/1":
			io.WriteString(w, `{"season_number":1,"name":"Saison 1","overview":"Winter.","air_date":"2011-04-17",
				"poster_path":"/season1abc.jpg","episodes":[
				{"episode_number":1,"name":"Winter <b>is</b> coming","air_date":"2011-04-17","runtime":62,"still_path":"/still1abcd.jpg",
					"vote_average":8.1,"vote_count":420,
					"crew":[{"id":44,"name":"Tim Van Patten","job":"Director","profile_path":"/tim12345.jpg"},{"id":45,"name":"David Benioff","job":"Teleplay"},
						{"id":46,"name":"Someone","job":"Key Grip"}],
					"guest_stars":[{"id":47,"name":"Guest <i>One</i>","character":"A knight","profile_path":"../bad.jpg"}]},
				{"episode_number":2,"name":"The Kingsroad","air_date":"soon","still_path":null},
				{"episode_number":3,"still_path":"../x.jpg"},{"episode_number":3,"name":"Twice"}]}`)
		case "/3/tv/1399/season/2/episode/3/external_ids":
			io.WriteString(w, `{"id":63058,"imdb_id":"tt1971833","tvdb_id":3436411}`)
		case "/3/tv/1399/season/2/episode/4/external_ids":
			io.WriteString(w, `{"id":63059,"imdb_id":null}`)
		case "/3/certification/movie/list":
			io.WriteString(w, `{"certifications":{"US":[{"certification":"G","meaning":"All ages","order":1},{"certification":"R","order":4}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClient(t *testing.T) {
	c := fakeTMDB(t)
	ctx := context.Background()

	p, err := c.Discover(ctx, "trending", "movie", 1)
	if err != nil {
		t.Fatal(err)
	}
	// The series is left out of a film list; an unsafe poster is dropped;
	// TMDB's 500 pages at most.
	if len(p.Titles) != 2 || p.TotalPages != 500 || p.Titles[0].Name != "Heat !" || p.Titles[0].Year != 1995 ||
		p.Titles[0].Poster != "/abcdefgh1.jpg" || p.Titles[1].Poster != "" {
		t.Errorf("trending: %+v", p)
	}
	if p, err := c.Discover(ctx, "upcoming", "series", 2); err != nil || len(p.Titles) != 1 || p.Titles[0].Kind != "series" || p.Titles[0].Year != 2011 {
		t.Errorf("upcoming series: %+v %v", p, err)
	}
	if p, err := c.Discover(ctx, "popular", "series", 1); err != nil || len(p.Titles) != 1 || p.Titles[0].Name != "Reacher" {
		t.Errorf("popular series: %+v %v", p, err)
	}

	rel, err := c.Release(ctx, "movie", 949)
	if err != nil {
		t.Fatal(err)
	}
	// Festivals aside, in theatres first; at home first on disc, in France.
	if r := rel.Ratings; !slices.Equal(r["US"], []string{"R"}) || !slices.Equal(r["FR"], []string{"12"}) || len(r) != 2 ||
		rel.Released != "1995-12-15" || rel.AtHome != "1996-05-20" {
		t.Errorf("film release: %+v", rel)
	}
	if rel, err := c.Release(ctx, "series", 1399); err != nil || !slices.Equal(rel.Ratings["US"], []string{"TV-MA"}) ||
		rel.Released != "2011-04-17" || rel.AtHome != "2011-04-17" {
		t.Errorf("series release: %+v %v", rel, err)
	}
	scales, err := c.Certifications(ctx, "movie")
	if err != nil || len(scales["US"]) != 2 || scales["US"][0].Meaning != "All ages" {
		t.Errorf("scales: %v %v", scales, err)
	}

	// Artwork in the client's language: the French logo before the English
	// one; an SVG never.
	c.Language = func() string { return "fr" }
	full, err := c.Title(ctx, "movie", 550)
	if err != nil {
		t.Fatal(err)
	}
	if art := full.Artwork; art.Poster != "/posterfr12.jpg" || art.Backdrop != "/backdrop12.jpg" || art.Logo != "/logofr1234.png" {
		t.Errorf("artwork: %+v", art)
	}
	// Its certifications come with the page: no request of their own.
	if full.Release == nil || full.Release.Released != "1999-10-15" {
		t.Errorf("release: %+v", full.Release)
	}

	// Seasons bundled in one request; one TMDB lacks is left out.
	seasons, err := c.Seasons(ctx, 1399, []int{1, 2, 3})
	if err != nil || len(seasons) != 2 || seasons[1].Name != "Saison 1" || len(seasons[2].Episodes) != 2 || seasons[2].Episodes[1].Name != "La nuit" {
		t.Errorf("seasons: %+v %v", seasons, err)
	}
	// Its other names, each once, in plain text; its own language.
	if full.OriginalName != "Fight Club" || full.Language != "en" || !slices.Equal(full.Names, []string{"El club de la lucha", "Club de combat"}) {
		t.Errorf("names: %q %q %q", full.OriginalName, full.Language, full.Names)
	}
	// Keywords: plain text, each once whatever its case, none empty.
	if !slices.Equal(full.Keywords, []string{"based on novel", "fight"}) {
		t.Errorf("keywords: %q", full.Keywords)
	}
	// The other IDs come with the page.
	if full.IMDb != "tt0137523" || full.Wikidata != "Q190050" || full.TVDB != 0 {
		t.Errorf("other IDs: %q %q %d", full.IMDb, full.Wikidata, full.TVDB)
	}
	// An episode's IMDb ID: one request, by its numbers in TMDB's order.
	if id, err := c.EpisodeIMDb(ctx, 1399, 2, 3); err != nil || id != "tt1971833" {
		t.Errorf("episode: %q %v", id, err)
	}
	if id, err := c.EpisodeIMDb(ctx, 1399, 2, 4); err != nil || id != "" {
		t.Errorf("episode without one: %q %v", id, err)
	}
	if _, err := c.EpisodeIMDb(ctx, 1399, 2, 5); !errors.Is(err, ErrNotFound) {
		t.Errorf("an episode TMDB lacks: %v", err)
	}
	if full.Name != "Fight Club" || full.Year != 1999 || full.Runtime != 139 || full.Tagline != "Mischief." ||
		full.ReleaseDate != "1999-10-15" || full.Rating != 8.4 || full.Votes != 31000 ||
		full.Overview != "An insomniac." || len(full.Cast) != 1 || full.Cast[0].Profile != "/norton1234.jpg" || full.Cast[0].ID != 819 {
		t.Errorf("title: %+v", full)
	}
	// A series' cast is the one over all its seasons.
	if s, err := c.Title(ctx, "series", 1400); err != nil || len(s.Cast) != 2 || s.Cast[0].Character != "Jerry" ||
		s.Cast[0].Profile != "/jerry12345.jpg" || s.Cast[1].Character != "" || s.Language != "" ||
		!slices.Equal(s.Names, []string{"Les Seinfeld"}) || s.TVDB != 79169 || !slices.Equal(s.Keywords, []string{"sitcom"}) ||
		s.IMDb != "" || s.Wikidata != "Q23733" {
		t.Errorf("series cast: %+v %v", s, err)
	}
	person, err := c.Person(ctx, 1245)
	if err != nil || person.Name != "Scarlett Johansson" || person.Birthday != "1984-11-22" || person.Profile != "/scarlett123.jpg" ||
		len(person.Credits) != 3 || person.Credits[0].Title.Kind != "movie" || person.Credits[0].Role != "Natasha" ||
		person.Credits[1].Title.Kind != "series" || !person.Credits[2].Crew || person.Credits[2].Role != "Director" {
		t.Errorf("person: %+v %v", person, err)
	}
	titles, people, err := c.Search(ctx, "evasion")
	if err != nil || len(titles) != 2 || titles[0].Name != "Évasion" || titles[1].Kind != "series" ||
		len(people) != 1 || people[0].Profile != "/sly1234567.jpg" {
		t.Errorf("search: %+v %+v %v", titles, people, err)
	}
	if id, err := c.Find(ctx, "series", "imdb", "tt0944947"); err != nil || id != 1399 {
		t.Errorf("find a series: %d %v", id, err)
	}
	if _, err := c.Find(ctx, "movie", "imdb", "tt0944947"); !errors.Is(err, ErrNotFound) {
		t.Errorf("not a film: %v", err)
	}
	if _, err := c.Find(ctx, "movie", "imdb", "../x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a bad ID: %v", err)
	}
	// Everything an ID names: an episode, by its series and numbers; what
	// isn't a title TMDB can name is left out.
	if named, err := c.FindAll(ctx, "imdb", "tt1480055"); err != nil ||
		!slices.Equal(named, []Named{{Kind: "episode", TMDB: 1399, Episode: 63056, Season: 1, Number: 1}}) {
		t.Errorf("find an episode: %+v %v", named, err)
	}
	if named, err := c.FindAll(ctx, "tvdb", "81189"); err != nil || !slices.Equal(named, []Named{{Kind: "series", TMDB: 1396}}) {
		t.Errorf("find by TVDB: %+v %v", named, err)
	}
	if named, err := c.FindAll(ctx, "imdb", "tt0000404"); err != nil || len(named) != 0 {
		t.Errorf("an ID TMDB doesn't know: %+v %v", named, err)
	}
	for _, bad := range [][2]string{{"imdb", "../x"}, {"tmdb", "603"}, {"tvdb", "1/2"}} {
		if _, err := c.FindAll(ctx, bad[0], bad[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("FindAll(%q, %q): %v", bad[0], bad[1], err)
		}
	}
	season, err := c.Season(ctx, 1399, 1)
	if err != nil || season.Poster != "/season1abc.jpg" || season.Name != "Saison 1" || season.AirDate != "2011-04-17" || len(season.Episodes) != 3 {
		t.Fatalf("season: %+v %v", season, err)
	}
	// Plain text, checked dates and stills, each episode once.
	if e := season.Episodes[0]; e.Name != "Winter is coming" || e.Runtime != 62 || e.Still != "/still1abcd.jpg" {
		t.Errorf("episode 1: %+v", e)
	}
	// Its rating, who directed and wrote it (a teleplay is writing; a grip
	// isn't kept), its guests (plain text, an unsafe photo dropped).
	if e := season.Episodes[0]; e.Rating != 8.1 || e.Votes != 420 || len(e.Crew) != 2 ||
		e.Crew[0] != (Person{ID: 44, Name: "Tim Van Patten", Character: "Director", Profile: "/tim12345.jpg"}) ||
		e.Crew[1].Character != "Writer" || len(e.Guests) != 1 || e.Guests[0].Name != "Guest One" || e.Guests[0].Profile != "" {
		t.Errorf("episode 1's details: %+v", e)
	}
	if e := season.Episodes[1]; e.Rating != 0 || e.Crew != nil || e.Guests != nil {
		t.Errorf("episode 2 has none: %+v", e)
	}
	if e := season.Episodes[1]; e.AirDate != "" || e.Still != "" {
		t.Errorf("episode 2: %+v", e)
	}
	if e := season.Episodes[2]; e.Still != "" || e.Number != 3 {
		t.Errorf("episode 3: %+v", e)
	}
	c.Language = nil

	if _, err := c.Title(ctx, "movie", 12345); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown title: %v", err)
	}
	bad, _ := New(c.base.String(), "eyJhbGciOiJIUzI1NiJ9.eyJ3cm9uZyI6dHJ1ZX0.a-wrong-read-access-token")
	if _, err := bad.Title(ctx, "movie", 949); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("wrong key: %v", err)
	}
}

// A 429 holds every request back as long as TMDB asks; the one refused is
// tried once more.
func TestTooManyRequests(t *testing.T) {
	var mu sync.Mutex
	calls, refused := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if !refused {
			refused = true
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"genres":[{"id":18,"name":"Drama"}]}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, testToken)
	other := *c // a copy, as the texts' keeper makes: it waits too
	ctx := context.Background()
	start := time.Now()
	var out struct{ Genres []struct{ Name string } }
	if err := c.get(ctx, "/genre/movie/list", nil, &out); err != nil || len(out.Genres) != 1 {
		t.Fatalf("after a 429: %v %+v", err, out)
	}
	if took := time.Since(start); took < 900*time.Millisecond {
		t.Errorf("didn't wait: %s", took)
	}
	// The gate is open again: no more waiting.
	start = time.Now()
	if err := other.get(ctx, "/genre/movie/list", nil, &out); err != nil || time.Since(start) > 500*time.Millisecond {
		t.Errorf("the copy: %v, %s", err, time.Since(start))
	}
	if calls != 3 {
		t.Errorf("calls: %d", calls)
	}
	// TMDB's waits are bounded.
	c.slow.close(0)
	if retryAfter(http.Header{"Retry-After": {"9999"}}) != 5*time.Minute || retryAfter(http.Header{}) != 10*time.Second ||
		retryAfter(http.Header{"Retry-After": {"10000000000"}}) != 5*time.Minute {
		t.Error("Retry-After bounds")
	}
}

// A read access token goes as a bearer, never in the URL; Check says
// whether TMDB takes it. TMDB's API keys aren't taken.
func TestTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/authentication" || r.Header.Get("Authorization") != "Bearer "+testToken || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"success":true}`)
	}))
	defer srv.Close()
	c, err := New(srv.URL, testToken)
	if err != nil || c.Check(context.Background()) != nil {
		t.Errorf("token: %v %v", err, c.Check(context.Background()))
	}
	wrong, _ := New(srv.URL, "eyJhbGciOiJIUzI1NiJ9.eyJ3cm9uZyI6dHJ1ZX0.another-signature")
	if err := wrong.Check(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("a wrong token: %v", err)
	}
	for _, bad := range []string{"", "short", "0123456789abcdef0123456789abcdef", "has spaces in it, which no TMDB token has at all…"} {
		if _, err := New(srv.URL, bad); err == nil {
			t.Errorf("%q taken as a token", bad)
		}
	}
}

// Titles like another, and a kind's titles in a genre, come as discovery
// pages do: those of another kind left out.
func TestRecommendationsAndByGenre(t *testing.T) {
	c := fakeTMDB(t)
	ctx := context.Background()
	p, err := c.Recommendations(ctx, "movie", 949)
	if err != nil || len(p.Titles) != 1 || p.Titles[0].TMDBID != 680 || p.TotalPages != 3 {
		t.Fatalf("recommendations: %+v %v", p, err)
	}
	p, err = c.ByGenre(ctx, "series", 18, 2)
	if err != nil || len(p.Titles) != 1 || p.Titles[0].TMDBID != 1399 || p.Titles[0].Kind != "series" {
		t.Fatalf("by genre: %+v %v", p, err)
	}
	if g := p.Titles[0].ListGenres; !slices.Equal(g, []int{18, 10765}) {
		t.Errorf("its genres: %v", g)
	}
	genres, err := c.Genres(ctx, "series")
	if err != nil || len(genres) != 2 || genres[0].Name != "Drama" || genres[1].ID != 10767 {
		t.Errorf("genres: %+v %v", genres, err)
	}
	if _, err := c.Genres(ctx, "person"); err == nil {
		t.Error("a person's genres asked for")
	}
	if _, err := c.ByGenre(ctx, "series", 0, 1); err == nil {
		t.Error("genre 0 asked for")
	}
	if _, err := c.Recommendations(ctx, "person", 1); err == nil {
		t.Error("a person's look-alikes asked for")
	}
}

// A title's logo alone: its images in the language and without text are
// asked for, and the one in the language is chosen, else the one without
// text, else none; a path that isn't one is never taken.
func TestLogo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		lang := r.URL.Query().Get("include_image_language")
		switch {
		case r.URL.Path == "/3/movie/550988/images" && lang == "fr,null":
			io.WriteString(w, `{"id":550988,"logos":[{"file_path":"../../etc/passwd","iso_639_1":"fr"},
				{"file_path":"/nolang1234.png","iso_639_1":null},{"file_path":"/frlogo1234.png","iso_639_1":"fr","iso_3166_1":"FR"}]}`)
		case r.URL.Path == "/3/tv/1399/images" && lang == "de,null":
			io.WriteString(w, `{"id":1399,"logos":[{"file_path":"/nolang1234.png","iso_639_1":null}]}`)
		case r.URL.Path == "/3/tv/1399/images" && lang == "en,null":
			io.WriteString(w, `{"id":1399,"logos":[]}`)
		case r.URL.Path == "/3/tv/1399":
			io.WriteString(w, `{"id":1399,"original_language":"en"}`)
		// No French logo, nor one without text: the server's English one.
		case r.URL.Path == "/3/movie/7/images" && lang == "fr,null,en":
			io.WriteString(w, `{"id":7,"logos":[{"file_path":"/enlogo1234.png","iso_639_1":"en"}]}`)
		// None in the server's languages: the original (Korean) one.
		case r.URL.Path == "/3/movie/8/images" && lang == "fr,null,en":
			io.WriteString(w, `{"id":8,"logos":[]}`)
		case r.URL.Path == "/3/movie/8":
			io.WriteString(w, `{"id":8,"original_language":"ko"}`)
		case r.URL.Path == "/3/movie/8/images" && lang == "ko":
			io.WriteString(w, `{"id":8,"logos":[{"file_path":"/kologo1234.png","iso_639_1":"ko"}]}`)
		// An English original on a French server: its English logo.
		case r.URL.Path == "/3/movie/9/images" && lang == "fr,null":
			io.WriteString(w, `{"id":9,"logos":[]}`)
		case r.URL.Path == "/3/movie/9":
			io.WriteString(w, `{"id":9,"original_language":"en"}`)
		case r.URL.Path == "/3/movie/9/images" && lang == "en":
			io.WriteString(w, `{"id":9,"logos":[{"file_path":"/enlogo9999.png","iso_639_1":"en"}]}`)
		case r.URL.Path == "/3/movie/1/images":
			io.WriteString(w, `{"id":2,"logos":[{"file_path":"/frlogo1234.png","iso_639_1":"fr"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := func(lang string) *Client {
		cp := *c
		cp.Language = func() string { return lang }
		return &cp
	}
	for _, tc := range []struct {
		lang, kind string
		id         int
		want       string
		err        error
	}{
		{"fr-CA", "movie", 550988, "/frlogo1234.png", nil},
		{"de-DE", "series", 1399, "/nolang1234.png", nil},
		{"", "series", 1399, "", nil},
		{"fr-CA", "movie", 1, "", ErrNotFound},     // another title's answer
		{"fr-CA", "movie", 404, "", ErrNotFound},   // TMDB doesn't know it
		{"fr-CA", "season", 1399, "", ErrNotFound}, // not a kind
		{"fr-CA en", "movie", 7, "/enlogo1234.png", nil},
		{"fr-CA en", "movie", 8, "/kologo1234.png", nil},
		{"fr-CA", "movie", 9, "/enlogo9999.png", nil},
	} {
		lang, others, _ := strings.Cut(tc.lang, " ")
		cl := in(lang)
		if others != "" {
			cl.Languages = func() []string { return []string{lang, others} }
		}
		got, err := cl.Logo(ctx, tc.kind, tc.id)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s %d in %q: %q %v, want %q %v", tc.kind, tc.id, tc.lang, got, err, tc.want, tc.err)
		}
	}
}

// A title's images are listed in every language, TMDB's paths only, and
// the answer must be the title's.
func TestTitleImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/3/movie/550988/images" && r.URL.RawQuery == "":
			io.WriteString(w, `{"id":550988,"posters":[{"file_path":"/frposter12.jpg","iso_639_1":"fr","width":2000,"height":3000},
				{"file_path":"../../etc/passwd","iso_639_1":"fr"},{"file_path":"/xxposter12.jpg","iso_639_1":"<b>"},
				{"file_path":"/noposter12.jpg","iso_639_1":null}],"logos":[{"file_path":"/enlogo1234.png","iso_639_1":"en"}]}`)
		case r.URL.Path == "/3/tv/1/images":
			io.WriteString(w, `{"id":2,"posters":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.TitleImages(context.Background(), "movie", 550988)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["poster"]) != 2 || got["poster"][0] != (Image{"/frposter12.jpg", "fr", 2000, 3000}) || got["poster"][1].Language != "" {
		t.Errorf("posters: %+v", got["poster"])
	}
	if len(got["backdrop"]) != 0 || len(got["logo"]) != 1 {
		t.Errorf("backdrops, logos: %+v", got)
	}
	if _, err := c.TitleImages(context.Background(), "series", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("another title's answer: %v", err)
	}
	if _, err := c.TitleImages(context.Background(), "season", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("not a kind: %v", err)
	}
}

// A search by kind asks TMDB's search of that kind, with the year as
// TMDB names it for each, and keeps popularity and votes.
func TestSearchKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/3/search/movie" && q.Get("query") == "heat" && q.Get("year") == "1995":
			io.WriteString(w, `{"results":[{"id":949,"title":"Heat","release_date":"1995-12-15","original_language":"en","popularity":42.5,"vote_count":7000},
				{"id":0,"title":"Bad id"}]}`)
		case r.URL.Path == "/3/search/tv" && q.Get("query") == "19-2" && q.Get("first_air_date_year") == "2011" && q.Get("year") == "":
			io.WriteString(w, `{"results":[{"id":38527,"name":"19-2","first_air_date":"2011-01-10","original_language":"fr","vote_count":-3}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	films, err := c.SearchKind(ctx, "movie", "heat", 1995)
	if err != nil || len(films) != 1 || films[0].TMDBID != 949 || films[0].Year != 1995 || films[0].Popularity != 42.5 || films[0].Votes != 7000 {
		t.Errorf("films: %+v %v", films, err)
	}
	series, err := c.SearchKind(ctx, "series", "19-2", 2011)
	if err != nil || len(series) != 1 || series[0].Language != "fr" || series[0].Votes != 0 {
		t.Errorf("series: %+v %v", series, err)
	}
	for _, kind := range []string{"season", ""} {
		if _, err := c.SearchKind(ctx, kind, "x", 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("kind %q: %v", kind, err)
		}
	}
}
