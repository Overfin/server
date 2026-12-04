package api

import (
	"net/url"
	"testing"
)

// What a listing may ask, and what it may not.
func TestListQuery(t *testing.T) {
	for query, want := range map[string]bool{
		"kind=movie":                            true,
		"kind=movie&sort=addedAt&order=desc":    true,
		"kind=series&genre=Drama&yearFrom=1990": true,
		"kind=season":                           false, // seasons are on their series' page
		"":                                      false, // any kind
		"kind=musicAlbum":                       false,
		"kind=movie&sort=random":                true,
		"kind=movie&sort=random&seed=abc":       true,
		"kind=movie&seed=abc":                   false, // a seed only for a shuffle
		"kind=movie&sort=lastPlayed":            true,
		"kind=movie&sort=popular":               false,
		"kind=movie&order=up":                   false,
		"kind=movie&played=false":               true,
		"kind=movie&played=maybe":               false,
		"kind=movie&inProgress=true":            true,
		"kind=series&favorite=true":             true,
		"kind=movie&yearFrom=1799":              false,
		"kind=movie&genre=a|b":                  false,
		"kind=movie&library=lib_x":              false,
		"kind=movie,season&inProgress=1":        false, // "movie,season" isn't one kind
	} {
		q, _ := url.ParseQuery(query)
		if _, got := listQuery(q); got != want {
			t.Errorf("%q: %v, want %v", query, got, want)
		}
	}
}
