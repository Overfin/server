// Package library translates Jellyfin's items into Overfin's own data model,
// as defined in the API specification. Only fields the model defines are
// ever produced; text is cleaned to plain text (SECURITY.md rule 15) and IDs
// are validated before they become Overfin IDs (rule 2).
package library

import (
	"regexp"
	"strings"

	"github.com/overfin/server/internal/jellyfin"
	"github.com/overfin/server/internal/textclean"
)

// Text limits, in bytes.
const maxName = 300

// ---- IDs --------------------------------------------------------------------

// ID prefixes for library objects. They wrap Jellyfin's own IDs, so no
// mapping table is needed (and none can drift).
const (
	ItemPrefix    = "item_"
	LibraryPrefix = "lib_"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// wrap validates a Jellyfin ID and gives it an Overfin prefix. It returns ""
// for an invalid ID, which callers treat as "skip this".
func wrap(prefix, jellyfinID string) string {
	id, err := jellyfin.NormalizeID(jellyfinID)
	if err != nil {
		return ""
	}
	return prefix + id
}

// Unwrap checks an Overfin ID of the given prefix and returns the Jellyfin ID
// inside it.
func Unwrap(prefix, id string) (string, bool) {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok || !hex32.MatchString(rest) {
		return "", false
	}
	return rest, true
}

// ---- Kinds ------------------------------------------------------------------

// kinds maps Jellyfin's item types to the kinds a listing can ask for
// (GET /titles' kind: films and series). Other types are never listed.
var kinds = map[string]string{
	"Movie":  "movie",
	"Series": "series",
}

// JellyfinTypes returns the Jellyfin types for an Overfin kind.
func JellyfinTypes(kind string) []string {
	var out []string
	for jf, k := range kinds {
		if k == kind {
			out = append(out, jf)
		}
	}
	return out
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

// Library is a library as the menu shows it: no image (Jellyfin's own
// library images aren't used).
type Library struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// ---- Translation ------------------------------------------------------------

// LibraryOf translates one of Jellyfin's user views into a library.
func LibraryOf(r *jellyfin.RawItem) (Library, bool) {
	id := wrap(LibraryPrefix, r.Id)
	if id == "" {
		return Library{}, false
	}
	return Library{ID: id, Name: textclean.Plain(r.Name, maxName), Kind: libraryKind(r.CollectionType)}, true
}

// PeerLibraryOf is a library taken from a paired server (ROADMAP.md
// milestone 6) as the menu shows it, by its ID on this server's site (32
// hex digits, as ours), its name here and its kind as Jellyfin's
// collection types.
func PeerLibraryOf(id, name, collectionType string) (Library, bool) {
	w := wrap(LibraryPrefix, id)
	if w == "" {
		return Library{}, false
	}
	return Library{ID: w, Name: textclean.Plain(name, maxName), Kind: libraryKind(collectionType)}, true
}

func libraryKind(collectionType string) string {
	switch collectionType {
	case "movies":
		return "movies"
	case "tvshows":
		return "shows"
	case "music":
		return "music"
	case "musicvideos":
		return "musicVideos"
	case "books":
		return "books"
	case "photos":
		return "photos"
	case "homevideos":
		return "homeVideos"
	case "livetv":
		return "liveTv"
	case "boxsets":
		return "collections"
	case "playlists":
		return "playlists"
	default:
		return "mixed"
	}
}
