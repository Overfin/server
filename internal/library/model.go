// Package library translates the index's items into Overfin's data model,
// as defined in the API specification. Only fields the model defines are
// ever produced; text is cleaned to plain text (SECURITY.md rule 15) and IDs
// are validated before they become Overfin IDs (rule 2).
package library

import (
	"regexp"
	"strings"

	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/textclean"
)

// Text limits, in bytes.
const maxName = 300

// ---- IDs --------------------------------------------------------------------

// ID prefixes for library objects. They wrap the index's IDs, so no
// mapping table is needed (and none can drift).
const (
	ItemPrefix    = "item_"
	LibraryPrefix = "lib_"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// wrap validates an index ID and gives it its prefix. It returns "" for
// an invalid ID, which callers treat as "skip this".
func wrap(prefix, raw string) string {
	id, err := media.NormalizeID(raw)
	if err != nil {
		return ""
	}
	return prefix + id
}

// Unwrap checks an Overfin ID of the given prefix and returns the index's
// ID inside it.
func Unwrap(prefix, id string) (string, bool) {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok || !hex32.MatchString(rest) {
		return "", false
	}
	return rest, true
}

// ---- Shapes from the API specification ----------------------------------------

type ImageRef struct {
	URL         string   `json:"url"`
	AspectRatio *float64 `json:"aspectRatio,omitempty"`
	BlurHash    string   `json:"blurHash,omitempty"`
}

type Images struct {
	Primary   *ImageRef  `json:"primary,omitempty"`
	Backdrops []ImageRef `json:"backdrops,omitempty"`
	Logo      *ImageRef  `json:"logo,omitempty"`
	Thumb     *ImageRef  `json:"thumb,omitempty"`
	// Textless is a film's or a series' poster without text, for the
	// background of a screen taller than wide.
	Textless *ImageRef `json:"textless,omitempty"`
}

type UserState struct {
	PositionMs    int64  `json:"positionMs,omitempty"`
	Played        bool   `json:"played"`
	PlayCount     int    `json:"playCount,omitempty"`
	Favorite      bool   `json:"favorite"`
	LastPlayedAt  string `json:"lastPlayedAt,omitempty"`
	UnplayedCount *int   `json:"unplayedCount,omitempty"`
}

// Library is a library as the menu shows it: no image.
type Library struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// ---- Translation ------------------------------------------------------------

// LibraryOf is a library as the menu shows it, this server's or one
// taken from a paired server (ROADMAP.md milestone 6), by its ID on this
// server's site (32 hex digits), its name here and its kind (films or
// series; "" when not known yet).
func LibraryOf(id, name, kind string) (Library, bool) {
	w := wrap(LibraryPrefix, id)
	if w == "" {
		return Library{}, false
	}
	k, ok := apiKinds[kind]
	if !ok {
		k = "mixed"
	}
	return Library{ID: w, Name: textclean.Plain(name, maxName), Kind: k}, true
}

// apiKinds are the libraries' kinds as the API names them; any other is
// "mixed".
var apiKinds = map[string]string{"films": "movies", "series": "shows"}
