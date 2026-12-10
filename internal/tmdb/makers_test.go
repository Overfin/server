package tmdb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// A title's page keeps who made it (a film's directors and writers, a
// series' creators), its studios, networks and countries, a series' state
// and size, and its trailer as a link; what doesn't look right is left out.
func TestTitleMakers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !strings.Contains(q.Get("append_to_response"), "videos") || q.Get("include_video_language") == "" {
			t.Errorf("%s asks %v", r.URL.Path, q)
		}
		switch r.URL.Path {
		case "/3/movie/10378":
			io.WriteString(w, `{"id":10378,"title":"Big Buck Bunny","release_date":"2008-04-10",
				"credits":{"cast":[],"crew":[{"id":1,"name":"Sacha Goedegebure","job":"Director"},
					{"id":1,"name":"Sacha Goedegebure","job":"Screenplay"},{"id":2,"name":"Someone","job":"Editor"}]},
				"production_companies":[{"name":"Blender Foundation"},{"name":"Blender Foundation"},{"name":"<b></b>"}],
				"production_countries":[{"iso_3166_1":"NL"},{"iso_3166_1":"nl"},{"iso_3166_1":"XYZ"}],
				"status":"Released",
				"videos":{"results":[{"iso_639_1":"en","key":"YE7VzlLtp-4","site":"YouTube","type":"Clip","official":true},
					{"iso_639_1":"en","key":"1084537","site":"Vimeo","type":"Trailer","official":false},
					{"iso_639_1":"en","key":"aqz-KE-bpKQ","site":"YouTube","type":"Trailer","official":true},
					{"iso_639_1":"en","key":"x","site":"Other","type":"Trailer","official":true}]}}`)
		case "/3/tv/1396":
			io.WriteString(w, `{"id":1396,"name":"Breaking Bad","first_air_date":"2008-01-20","last_air_date":"2013-09-29",
				"created_by":[{"id":66633,"name":"Vince Gilligan","profile_path":"/uFh3OrBvkwKSU3N5y0XnXOhqBJz.jpg"}],
				"networks":[{"name":"AMC"}],"origin_country":["US"],"production_countries":[{"iso_3166_1":"CA"}],
				"status":"Ended","number_of_seasons":5,"number_of_episodes":62,
				"videos":{"results":[{"iso_639_1":"fr","key":"HhesaQXLuRY","site":"YouTube","type":"Teaser","official":false}]}}`)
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
	film, err := c.Title(ctx, "movie", 10378)
	if err != nil {
		t.Fatal(err)
	}
	if len(film.Crew) != 2 || film.Crew[0] != (Person{ID: 1, Name: "Sacha Goedegebure", Character: "Director"}) ||
		film.Crew[1].Character != "Writer" {
		t.Errorf("crew: %+v", film.Crew)
	}
	if !slices.Equal(film.Studios, []string{"Blender Foundation"}) || !slices.Equal(film.Countries, []string{"NL"}) {
		t.Errorf("studios %q, countries %q", film.Studios, film.Countries)
	}
	if film.Status != "" || film.SeasonCount != 0 || film.LastAirDate != "" {
		t.Errorf("a film's series facts: %+v", film)
	}
	if film.Trailer != "https://www.youtube.com/watch?v=aqz-KE-bpKQ" {
		t.Errorf("trailer: %q", film.Trailer)
	}
	series, err := c.Title(ctx, "series", 1396)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Crew) != 1 || series.Crew[0].Name != "Vince Gilligan" || series.Crew[0].Character != "Creator" ||
		series.Crew[0].Profile == "" {
		t.Errorf("creators: %+v", series.Crew)
	}
	if !slices.Equal(series.Networks, []string{"AMC"}) || !slices.Equal(series.Countries, []string{"US"}) {
		t.Errorf("networks %q, countries %q", series.Networks, series.Countries)
	}
	if series.Status != "ended" || series.SeasonCount != 5 || series.EpisodeCount != 62 || series.LastAirDate != "2013-09-29" {
		t.Errorf("state: %q %d %d %q", series.Status, series.SeasonCount, series.EpisodeCount, series.LastAirDate)
	}
	if series.Trailer != "https://www.youtube.com/watch?v=HhesaQXLuRY" {
		t.Errorf("a teaser in another language, the only one: %q", series.Trailer)
	}
}

// The trailer is one in the language asked first, then English, then any;
// a trailer before a teaser at each; an official one first.
func TestTrailer(t *testing.T) {
	v := func(lang, key, typ string, official bool) rawVideo {
		return rawVideo{Language: lang, Key: key, Site: "YouTube", Type: typ, Official: official}
	}
	for _, tc := range []struct {
		lang   string
		videos []rawVideo
		want   string
	}{
		{"fr-CA", []rawVideo{v("en", "aaaaaaaaaaa", "Trailer", true), v("fr", "bbbbbbbbbbb", "Teaser", false)}, "bbbbbbbbbbb"},
		{"fr", []rawVideo{v("de", "aaaaaaaaaaa", "Trailer", true), v("en", "bbbbbbbbbbb", "Teaser", false)}, "bbbbbbbbbbb"},
		{"", []rawVideo{v("en", "aaaaaaaaaaa", "Teaser", true), v("en", "bbbbbbbbbbb", "Trailer", false)}, "bbbbbbbbbbb"},
		{"en", []rawVideo{v("en", "aaaaaaaaaaa", "Trailer", false), v("en", "bbbbbbbbbbb", "Trailer", true)}, "bbbbbbbbbbb"},
		{"en", []rawVideo{v("en", "aaaaaaaaaaa", "Featurette", true), v("en", "bad key", "Trailer", true)}, ""},
	} {
		got := trailer(tc.videos, tc.lang)
		want := ""
		if tc.want != "" {
			want = "https://www.youtube.com/watch?v=" + tc.want
		}
		if got != want {
			t.Errorf("%s %+v: %q, want %q", tc.lang, tc.videos, got, want)
		}
	}
}

// An English original on a server in French alone: none in French nor
// without text, its English logo, among the images its page brought
// (English is always asked for there), without asking again.
func TestTitleOriginalEnglishLogo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/movie/11":
			io.WriteString(w, `{"id":11,"title":"Film","original_language":"en","release_date":"2001-01-01",
				"images":{"logos":[{"file_path":"/enlogo1111.png","iso_639_1":"en"}]}}`)
		default:
			t.Errorf("asked for %s %s", r.URL.Path, r.URL.RawQuery)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	c.Language = func() string { return "fr-CA" }
	film, err := c.Title(context.Background(), "movie", 11)
	if err != nil {
		t.Fatal(err)
	}
	if film.Artwork.Logo != "/enlogo1111.png" {
		t.Errorf("logo %q", film.Artwork.Logo)
	}
}
