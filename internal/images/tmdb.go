package images

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/upstream"
)

// TMDB's image server: the only host Overfin fetches TMDB images from
// (SECURITY.md rule 10). Browsers never contact it (rule 64). A variable
// for tests only.
var tmdbImageBase = "https://image.tmdb.org/t/p/"

// TMDBRef is a parsed TMDB image ID (ParseArtwork). The file is the image
// path TMDB gives, without its slash and extension.
type TMDBRef struct {
	Kind   string // movie, series; "" for a library title's artwork
	TMDBID int
	Type   string // poster, backdrop, profile (a cast member's photo), logo, still
	Path   string // as TMDB gives it: "/abc123.jpg"
}

// artworkPattern is a title's image: tmdbart_<type>_<file>_<ext>, a
// poster, backdrop, logo, still, or a cast member's photo (profile). The
// titles it belongs to are found from its path.
var artworkPattern = regexp.MustCompile(`^tmdbart_(poster|backdrop|logo|still|profile)_([A-Za-z0-9]{8,64})_(jpg|png)$`)

// ParseArtwork validates a library artwork ID.
func ParseArtwork(id string) (TMDBRef, error) {
	m := artworkPattern.FindStringSubmatch(id)
	if m == nil {
		return TMDBRef{}, ErrInvalid
	}
	return TMDBRef{Type: m[1], Path: "/" + m[2] + "." + m[3]}, nil
}

// ArtworkID is the image ID of a library title's artwork at path; "" when
// the path isn't one.
func ArtworkID(typ, path string) string {
	m := tmdbPath.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return fmt.Sprintf("tmdbart_%s_%s_%s", typ, m[1], m[2])
}

var tmdbPath = regexp.MustCompile(`^/([A-Za-z0-9]{8,64})\.(jpg|png)$`)

// Overfin makes TMDB's images the sizes it wants itself (Shrink), from one
// original each: TMDB's original, at its full size. Sizes are widths, each
// type's from a few (ladders), so only those are ever made and kept.

// ladders are the widths Overfin serves of each type of TMDB image, from
// the smallest. A poster's are the real pixels the site draws it at on a
// phone (1080, 1179 and 1290 wide), 1080p, 1440p and 4K: a card 302,
// 330, 361, 210, 280, 420; the title page's 594, 648, 710, 400, 534, 800
// (decided 2026-12-03).
var ladders = map[string][]int{
	"poster":   {210, 280, 302, 330, 361, 400, 420, 534, 594, 648, 710, 800},
	"backdrop": {320, 640, 1280, 1920, 3840},
	"logo":     {250, 500, 1000, 2000},
	"still":    {320, 640, 1280},
	"profile":  {200, 400, 800},
}

// named are the widths the size names small, medium and large stand for.
var named = map[string]map[string]int{
	"poster":   {"small": 210, "medium": 400, "large": 800},
	"backdrop": {"small": 640, "medium": 1280, "large": 1920},
	"logo":     {"small": 250, "medium": 500, "large": 1000},
	"still":    {"small": 320, "medium": 640, "large": 1280},
	"profile":  {"small": 200, "medium": 400, "large": 800},
}

// originals are what Overfin keeps of each type as its original: TMDB's
// original, at its full size; the fallback, TMDB's largest ready-made size, for an
// original Overfin doesn't take (over MaxDimension, or WebP).
var originals = map[string]struct{ fallback string }{
	"poster": {"w780"}, "backdrop": {"w1280"}, "logo": {"w500"}, "still": {"w300"}, "profile": {"h632"},
}

// Width is the width Overfin serves of a type of TMDB image for one asked
// for: the next in its ladder, or its largest; false for a type it has
// none of, or a width that isn't one.
func Width(typ string, asked int) (int, bool) {
	ladder, ok := ladders[typ]
	if !ok || asked <= 0 {
		return 0, false
	}
	for _, w := range ladder {
		if w >= asked {
			return w, true
		}
	}
	return ladder[len(ladder)-1], true
}

// NamedWidth is the width a size name (small, medium, large) stands for,
// for a type of TMDB image.
func NamedWidth(typ, size string) (int, bool) {
	w, ok := named[typ][size]
	return w, ok
}

// Largest is the largest width served of a type.
func Largest(typ string) int {
	if l := ladders[typ]; len(l) > 0 {
		return l[len(l)-1]
	}
	return 0
}

// Smallest is the smallest width served of a type: the control panel's
// thumbnails.
func Smallest(typ string) int {
	if l := ladders[typ]; len(l) > 0 {
		return l[0]
	}
	return 0
}

var tmdbHTTP = &http.Client{
	Timeout: 15 * time.Second,
	// Never follow a redirect (rule 12).
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// TMDB returns a TMDB image, width pixels wide (one of Width's), made by
// Overfin from its original. check runs first, every time, even for cached
// images: it says whether the profile may see the title, and that ref's
// path is the title's real one, so invented paths never reach TMDB or the
// cache. An image whose original is kept on disk (a library title's, Keep)
// has its sizes narrower than it kept there too: one Keep hasn't made yet
// is made now, ahead of it. The original is every size it's no wider than. Where the image came from goes in the request's slow log
// (routes.Note).
func (p *Pipeline) TMDB(ctx context.Context, ref TMDBRef, width int, check func(ctx context.Context) error) ([]byte, string, error) {
	if !slices.Contains(ladders[ref.Type], width) {
		return nil, "", ErrInvalid
	}
	if err := check(ctx); err != nil {
		return nil, "", err
	}
	gen := p.generation()
	contentType := contentTypeOf(ref.Type)
	key := "tmdb/" + ref.Type + ref.Path + "/" + strconv.Itoa(width) // a logo's a PNG, the rest JPEG
	if e, ok := p.cache.get(key); ok {
		routes.Note(ctx, "in memory")
		return e.data, e.contentType, nil
	}
	made := p.keptFile(ref, strconv.Itoa(width))
	if made != "" {
		if data, err := os.ReadFile(made); err == nil {
			routes.Note(ctx, "kept")
			p.putSince(gen, key, entry{data: data, contentType: contentType})
			return data, contentType, nil
		}
	}
	original, kept, err := p.original(ctx, gen, ref, p.slots)
	if err != nil {
		return nil, "", err
	}
	// An original no wider than asked is that size, as it is: nothing to
	// make or keep. It's Overfin's own encoding: its header can be trusted.
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(original)); err == nil && cfg.Width <= width {
		if kept {
			routes.Note(ctx, "kept")
		}
		p.putSince(gen, key, entry{data: original, contentType: contentType})
		return original, contentType, nil
	}
	data, err := p.sized(ctx, original, contentType, width, p.slots)
	if err != nil {
		return nil, "", err
	}
	if kept && made != "" {
		routes.Note(ctx, "made from the kept original")
		// Not kept is only slower next time: never a failure.
		_ = p.keptSince(gen, made, data)
	}
	p.putSince(gen, key, entry{data: data, contentType: contentType})
	return data, contentType, nil
}

// original is a TMDB image's original as Overfin keeps it: from disk when
// it's kept there (true), else from memory, else fetched now.
func (p *Pipeline) original(ctx context.Context, gen uint64, ref TMDBRef, slots chan struct{}) ([]byte, bool, error) {
	if file := p.keptFile(ref, "original"); file != "" {
		if data, err := os.ReadFile(file); err == nil {
			return data, true, nil
		}
	}
	key := "tmdb/" + ref.Type + ref.Path + "/original"
	if e, ok := p.cache.get(key); ok {
		routes.Note(ctx, "original in memory")
		return e.data, false, nil
	}
	routes.Note(ctx, "fetched from TMDB")
	data, err := p.fetchOriginal(ctx, ref, slots)
	if err != nil {
		return nil, false, err
	}
	p.putSince(gen, key, entry{data: data, contentType: contentTypeOf(ref.Type)})
	return data, false, nil
}

// sized makes an original width pixels wide (never wider than it is), in
// one of slots.
func (p *Pipeline) sized(ctx context.Context, original []byte, contentType string, width int, slots chan struct{}) ([]byte, error) {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-slots }()
	// An original is Overfin's own encoding, checked when it arrived.
	outs, w, err := transform(original, []int{width}, contentType)
	if err != nil {
		return nil, err
	}
	if w <= width {
		return original, nil
	}
	return outs[0], nil
}

// contentTypeOf is what an image of type typ is encoded as: logos keep
// their transparency.
func contentTypeOf(typ string) string {
	if typ == "logo" {
		return "image/png"
	}
	return "image/jpeg"
}

// fetchOriginal fetches a TMDB image's original and makes it Overfin's:
// checked and encoded again, at its full size. TMDB's largest ready-made size stands in for an original Overfin
// doesn't take (over MaxDimension, or WebP whatever its name says).
//
// An image TMDB has none of, or only a bad one of (one no worker could
// make in time, say), is refused for refusedAgain without asking TMDB
// again: by Keep's passes and by visitors' requests alike, so one bad
// poster can't have every visitor download it and hold a decode slot.
func (p *Pipeline) fetchOriginal(ctx context.Context, ref TMDBRef, slots chan struct{}) ([]byte, error) {
	ladder := ladders[ref.Type]
	if len(ladder) == 0 {
		return nil, ErrInvalid
	}
	key := ref.Type + ref.Path
	if err := p.refused.lately(key); err != nil {
		return nil, err
	}
	data, err := p.makeOriginal(ctx, ref, slots)
	if errors.Is(err, ErrHidden) || errors.Is(err, ErrUnsafe) {
		p.refused.add(key, err)
	}
	return data, err
}

// makeOriginal is fetchOriginal's work, its refusals not remembered.
func (p *Pipeline) makeOriginal(ctx context.Context, ref TMDBRef, slots chan struct{}) ([]byte, error) {
	raw, err := p.download(ctx, ref, "original")
	// One too big to take gives way to the ready-made size, as one Overfin
	// can't read does.
	fallback := errors.Is(err, ErrUnsafe)
	if fallback {
		raw, err = p.download(ctx, ref, originals[ref.Type].fallback)
	}
	if err != nil {
		return nil, err
	}
	outs, err := p.transformIn(ctx, slots, raw, ref.Type)
	if errors.Is(err, ErrUnsafe) && !fallback {
		// Downloaded with the slot let go: a download (up to 15 s) mustn't
		// hold one of the few every visitor's pictures are made in.
		if raw, err = p.download(ctx, ref, originals[ref.Type].fallback); err != nil {
			return nil, err
		}
		outs, err = p.transformIn(ctx, slots, raw, ref.Type)
	}
	if err != nil {
		return nil, err
	}
	return outs[0], nil
}

// transformIn makes an image's original in one of slots.
func (p *Pipeline) transformIn(ctx context.Context, slots chan struct{}, raw []byte, kind string) ([][]byte, error) {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-slots }()
	outs, _, err := transform(raw, []int{0}, contentTypeOf(kind))
	return outs, err
}

// download fetches a TMDB image at one of TMDB's sizes, as it is: at most
// media.MaxImageBytes (ErrUnsafe beyond), ErrHidden when TMDB has none
// (404); any other answer is an error of the moment, not a refusal.
func (p *Pipeline) download(ctx context.Context, ref TMDBRef, size string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tmdbImageBase+size+ref.Path, nil)
	if err != nil {
		return nil, err
	}
	res, err := tmdbHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("images: TMDB: %w", upstream.Plain(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		if res.StatusCode == http.StatusNotFound {
			return nil, ErrHidden
		}
		return nil, fmt.Errorf("images: TMDB answered %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, media.MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > media.MaxImageBytes {
		return nil, ErrUnsafe
	}
	return raw, nil
}
