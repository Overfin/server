package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/imagesize"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/previews"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/store"
)

// Library serves browsing: libraries, item queries, details and the home
// rows, from Overfin's index; what each profile may see is Overfin's to
// decide (access.go), and what it did with titles is Overfin's to keep.
type Library struct {
	Sessions    *Sessions
	Provisioner *provision.Provisioner
	Images      *images.Pipeline
	// Previews are the seek-bar previews Overfin makes, nil when it
	// doesn't (no ffmpeg).
	Previews  *previews.Keeper
	CursorKey []byte
	Logger    *slog.Logger
	// Titles, when set, fetches from TMDB what a title's page needs and
	// the catalog doesn't have yet, and searches it.
	Titles *catalog.Titles
	// Texts, when set, fetches titles' texts in the account's language when
	// they're shown without them.
	Texts *catalog.Texts
	// Searches, when set, limits how often each account searches.
	Searches *AccountLimiter
	// Lookups limits what each account has TMDB asked about titles not
	// kept yet (describe); nil: no limit.
	Lookups *AccountLimiter
	// Interests, when set, lists what profiles keep for later (the
	// watchlist), by title key: who a title leaving soon is shown to.
	Interests func(ctx context.Context) ([]store.ProfileTitle, error)
	// Delivery carries out plays of the copy index's copies (package
	// delivery); nil without it. Title pages say from it what the server
	// converts to, and whether players may get a copy's file.
	Delivery *delivery.Executor
	// MaxBitrateKbps is the operator's cap on a play; 0 for none.
	MaxBitrateKbps int
	// CopyKey makes the IDs players know paired servers' copies by
	// (keys.CopyID); nil: their copies aren't offered.
	CopyKey []byte
}

func (Library) Name() string { return "library" }

func (l Library) Register(r *routes.Registrar) error {
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /api/v1/libraries":   l.libraries,
		"GET /api/v1/genres":      l.genres,
		"GET /api/v1/categories":  l.categories,
		"GET /api/v1/languages":   l.languages,
		"GET /api/v1/images/{id}": l.image,
		// Titles, in a library or not (milestone 5).
		"GET /api/v1/titles":              l.titles,
		"GET /api/v1/titles/latest":       l.latestTitles,
		"GET /api/v1/titles/continue":     l.continueTitles,
		"GET /api/v1/titles/leaving":      l.leavingTitles,
		"GET /api/v1/titles/{id}":         l.title,
		"GET /api/v1/titles/{id}/similar": l.similar,
		"GET /api/v1/titles/recommended":  l.recommended,
		"GET /api/v1/titles/{id}/up-next": l.upNext,
		"GET /api/v1/people/{id}":         l.person,
		// TMDB's series of films a library has films of.
		"GET /api/v1/collections":      l.collections,
		"GET /api/v1/collections/{id}": l.collection,
		"POST /api/v1/search":          l.search,
		// What the profile does with titles (rule 58).
		"PUT /api/v1/titles/{id}/played":            l.markTitlePlayed,
		"DELETE /api/v1/titles/{id}/played":         l.unmarkTitlePlayed,
		"PUT /api/v1/titles/{id}/favorite":          l.markTitleFavorite,
		"DELETE /api/v1/titles/{id}/favorite":       l.unmarkTitleFavorite,
		"PUT /api/v1/titles/{id}/not-interested":    l.markNotInterested,
		"DELETE /api/v1/titles/{id}/not-interested": l.unmarkNotInterested,
		"DELETE /api/v1/titles/{id}/progress":       l.forgetTitleProgress,
		"DELETE /api/v1/me/history":                 l.clearHistory,
		// The profile's playback events, the History page (events.go).
		"GET /api/v1/me/playbacks":         l.playbackEvents,
		"DELETE /api/v1/me/playbacks":      l.removePlaybackEvents,
		"DELETE /api/v1/me/playbacks/{id}": l.removePlaybackEvent,
	} {
		if err := r.HandleFunc(pattern, h); err != nil {
			return err
		}
	}
	return nil
}

// indexReady reports whether the catalog's index can answer listings: once
// it has read the whole library at least once.
func (l Library) indexReady(r *http.Request) bool {
	st, err := l.Provisioner.Store.CatalogState(r.Context())
	return err == nil && st.Pass > 0
}

// active returns the caller's active profile, or writes the problem and
// returns nil.
func (l Library) active(w http.ResponseWriter, r *http.Request) *store.Profile {
	if c := l.Sessions.Current(w, r); c != nil {
		return c.Profile
	}
	return nil
}

// ---- Endpoints --------------------------------------------------------------

func (l Library) libraries(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	libs, err := l.allowedLibraries(r.Context(), p)
	if err != nil {
		l.storeError(w, err)
		return
	}
	out := []library.Library{}
	for _, lb := range libs {
		if lib, ok := library.LibraryOf(lb.ID, lb.Name, lb.Kind); ok {
			out = append(out, lib)
		}
	}
	// Then those taken from paired servers (ROADMAP.md milestone 6), but
	// for a profile limited to some libraries or categories (rule 42).
	a, err := l.access(r.Context(), p)
	if err != nil {
		l.storeError(w, err)
		return
	}
	if !a.Limited() {
		theirs, err := l.Provisioner.Store.MenuLibraries(r.Context(), a.TrustedOnly())
		if err != nil {
			l.storeError(w, err)
			return
		}
		for _, m := range theirs {
			if lib, ok := library.LibraryOf(m.ID, m.Name, m.Kind); ok {
				out = append(out, lib)
			}
		}
	}
	writeOK(w, map[string]any{"items": out})
}

// shuffle orders ids by HMAC-SHA256(seed, id). Unlike a seeded random
// generator, this never changes between Go versions, and each item's place
// depends only on the seed and its own ID.
func shuffle(ids []string, seed string) {
	score := make(map[string][]byte, len(ids))
	for _, id := range ids {
		h := hmac.New(sha256.New, []byte(seed))
		h.Write([]byte(id))
		score[id] = h.Sum(nil)
	}
	sort.Slice(ids, func(i, j int) bool { return bytes.Compare(score[ids[i]], score[ids[j]]) < 0 })
}

func newSeed() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// genres lists the genres of a library's films and series, from the index,
// counting only what the profile may see; nothing until the index is read.
func (l Library) genres(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r, "library", "category") {
		return
	}
	cat, ok := l.categoryFilter(w, r)
	if !ok {
		return
	}
	var lib string
	if s := r.URL.Query().Get("library"); s != "" {
		var ok bool
		if lib, ok = library.Unwrap(library.LibraryPrefix, s); !ok {
			problem.Send(w, problem.InvalidRequest, "")
			return
		}
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	type genre struct {
		Name      string `json:"name"`
		ItemCount int    `json:"itemCount"`
	}
	out := []genre{}
	if l.indexReady(r) {
		a, err := l.access(r.Context(), p)
		if err != nil {
			l.storeError(w, err)
			return
		}
		all, err := l.Provisioner.Store.CatalogGenres(r.Context(), lib, cat, a)
		if err != nil {
			l.storeError(w, err)
			return
		}
		for _, g := range all {
			out = append(out, genre{g.Name, g.Count})
		}
	}
	writeOK(w, map[string]any{"items": out})
}

// image serves one image, access-checked and re-encoded (rules 16 and 39).
// Anything wrong, including an item the profile may not see, is "not found".
func (l Library) image(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r, "size", "width") {
		return
	}
	size := r.URL.Query().Get("size")
	if size == "" {
		size = "medium"
	}
	if id := r.PathValue("id"); strings.HasPrefix(id, "tmdbart_") {
		// TMDB's artwork, at the width asked (rounded up to one Overfin
		// makes), else the one size stands for.
		ref, err := images.ParseArtwork(id)
		width, ok := 0, false
		if err == nil {
			if asked := r.URL.Query().Get("width"); asked != "" {
				n, convErr := strconv.Atoi(asked)
				width, ok = imagesize.Width(ref.Type, n)
				ok = ok && convErr == nil && r.URL.Query().Get("size") == ""
			} else {
				width, ok = imagesize.NamedWidth(ref.Type, size)
			}
		}
		if !ok {
			problem.Send(w, problem.NotFound, "")
			return
		}
		if p := l.active(w, r); p != nil {
			l.artworkImage(w, r, p, ref, width)
		}
		return
	}
	if id, ok := strings.CutPrefix(r.PathValue("id"), frameImage); ok {
		if p := l.active(w, r); p != nil {
			l.frame(w, r, p, id)
		}
		return
	}
	if id, ok := strings.CutPrefix(r.PathValue("id"), uploadImage); ok {
		// Its width comes with its kind, once it's read (uploadedImage).
		if p := l.active(w, r); p != nil {
			l.uploadedImage(w, r, p, id)
		}
		return
	}
	// No other kind of image.
	problem.Send(w, problem.NotFound, "")
}

// ---- Paging -----------------------------------------------------------------

// cursorBinding describes the query canonically: route, profile and every
// parameter except the cursor itself and a shuffle's seed, in a fixed
// order (a parameter's values in theirs). The seed is in the cursor (a
// seed given beside it must be the same): a client keeps the seed the
// first page chose and sends it with the next, as the SDK's pages() does.
func cursorBinding(r *http.Request, profileID string) string {
	q := r.URL.Query()
	q.Del("cursor")
	q.Del("seed")
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(r.URL.Path + "\n" + profileID)
	for _, k := range keys {
		// Values as given: a handler reads a repeated one's first, so
		// "order=asc&order=desc" isn't "order=desc&order=asc" (rule 56).
		b.WriteString("\n" + k + "=" + strings.Join(q[k], "\x1f"))
	}
	return b.String()
}

// ---- Parameter parsing ------------------------------------------------------

// onlyParams refuses any query parameter not in allowed, so a typo never
// silently changes a query.
func onlyParams(w http.ResponseWriter, r *http.Request, allowed ...string) bool {
	for k := range r.URL.Query() {
		if !slices.Contains(allowed, k) {
			problem.Send(w, problem.InvalidRequest, "unknown parameter")
			return false
		}
	}
	return true
}

func parseLimit(s string) (int, bool) {
	if s == "" {
		return 50, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1 && n <= 200
}

func writeOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
