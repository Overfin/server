// Package images serves images safely (SECURITY.md rules 16 and 39).
//
// Every image is checked against the active profile before it is served,
// even from cache. Every image is then decoded and re-encoded, which
// strips metadata (GPS included) and anything crafted to exploit image
// decoders. Dimensions are read from the header first, so a small file
// claiming to be enormous never gets decoded.
package images

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strconv"
	"sync"
	"time"
)

// Limits on what gets decoded.
const (
	MaxDimension = 4096
	maxPixels    = MaxDimension * MaxDimension
)

var (
	// ErrInvalid: the image ID is malformed. Callers answer "not found".
	ErrInvalid = errors.New("images: invalid image ID")
	// ErrHidden: the profile may not see the item the image belongs to.
	ErrHidden = errors.New("images: not visible")
	// ErrUnsafe: the upstream image is not a decodable JPEG or PNG within
	// the limits.
	ErrUnsafe = errors.New("images: unsafe or unsupported image")
)

// Sizes are the size names clients may ask for (Info.imageSizes).
var Sizes = []string{"small", "medium", "large"}

// Pipeline fetches, checks, re-encodes and caches images.
type Pipeline struct {
	// ArtworkDir, when set, is where library titles' artwork is kept on
	// disk (Keep), and served from.
	ArtworkDir string
	cache      *lru
	// slots limits how many images are decoded at once. A full-size image
	// decodes to about 64 MB of pixels; without a limit, a burst of
	// requests could exhaust memory.
	slots chan struct{}
	// background is the one slot background work (Keep) decodes in: it
	// never takes a visitor's.
	background chan struct{}
	// fetching are the TMDB originals being fetched, by type and path,
	// under fetchMu; fetchSlots limits how many (fetchOriginal).
	fetchMu    sync.Mutex
	fetching   map[string]*fetch
	fetchSlots chan struct{}
	// refused are the TMDB images refused lately (fetchOriginal).
	refused refusals
	// keepFailed: the originals Keep failed on lately, and when: left
	// keepFailedFor, so ten always failing at the head of the list don't
	// stop every pass before the rest (and the deletions after them).
	keepMu     sync.Mutex
	keepFailed map[string]time.Time
	// forgets counts ForgetKept's calls, under forgetMu (held to write
	// for one): TMDB's images fetched before one are never kept after it,
	// on disk or in memory (SECURITY.md rule 80).
	forgetMu sync.RWMutex
	forgets  uint64
}

// DecodeSlots is how many images may be decoded at the same time.
const DecodeSlots = 4

// New returns a pipeline caching up to cacheBytes of encoded images.
func New(cacheBytes int) *Pipeline {
	return &Pipeline{
		cache:      newLRU(cacheBytes),
		slots:      make(chan struct{}, DecodeSlots),
		background: make(chan struct{}, 1),
		fetching:   map[string]*fetch{},
		fetchSlots: make(chan struct{}, FetchSlots),
	}
}

// Reencode checks an image and encodes it again as contentType. Only JPEG
// and PNG are accepted, and their dimensions are checked from the header
// before anything is decoded. Nothing from the original file survives except
// its pixels.
func Reencode(raw []byte, contentType string) ([]byte, error) {
	outs, _, err := transform(raw, []int{0}, contentType)
	if err != nil {
		return nil, err
	}
	return outs[0], nil
}

var prepareSlots = make(chan struct{}, 2)

// Prepare makes an uploaded image Overfin's: checked and decoded as
// Reencode does, no wider than maxWidth (Shrink; 0: as wide as it is), encoded again as
// contentType. Every image Overfin keeps goes through it or Reencode.
//
// Uploads decode two at a time: a decoded picture may take up to 64 MiB
// of memory, and several sent at once (a panel's whole branding, a few
// tabs) shouldn't take more than that many.
func Prepare(raw []byte, maxWidth int, contentType string) ([]byte, error) {
	prepareSlots <- struct{}{}
	defer func() { <-prepareSlots }()
	outs, _, err := transform(raw, []int{maxWidth}, contentType)
	if err != nil {
		return nil, err
	}
	return outs[0], nil
}

// Resized returns an image Overfin holds the original of (an upload, say)
// width pixels wide (never wider than it is), remembered in memory under
// key and the width.
func (p *Pipeline) Resized(ctx context.Context, key string, original []byte, contentType string, width int) ([]byte, error) {
	k := key + "/" + strconv.Itoa(width)
	if e, ok := p.cache.get(k); ok {
		return e.data, nil
	}
	data, err := p.sized(ctx, original, contentType, width, p.slots)
	if err != nil {
		return nil, err
	}
	p.cache.put(k, entry{data: data, contentType: contentType})
	return data, nil
}

// decodeChecked decodes an image Reencode would take: a JPEG or a PNG, its
// dimensions checked from its header first; ErrUnsafe otherwise.
func decodeChecked(raw []byte) (image.Image, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png") {
		return nil, ErrUnsafe
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDimension || cfg.Height > MaxDimension ||
		cfg.Width*cfg.Height > maxPixels {
		return nil, ErrUnsafe
	}
	// 16 bits a channel decode to twice the memory, and resizing them takes
	// more again: a quarter of the pixels, so one fits what a slot allows.
	if deep(cfg.ColorModel) && cfg.Width*cfg.Height > maxPixels/4 {
		return nil, ErrUnsafe
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrUnsafe
	}
	return img, nil
}

// deep says whether a color model has 16 bits a channel.
func deep(m color.Model) bool {
	return m == color.RGBA64Model || m == color.NRGBA64Model || m == color.Gray16Model
}

// encode writes img as contentType: a PNG, else a JPEG.
func encode(img image.Image, contentType string) ([]byte, error) {
	var out bytes.Buffer
	var err error
	switch contentType {
	case "image/png":
		err = png.Encode(&out, img)
	default:
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Fetched returns an image fetch gets, re-encoded as JPEG and kept in
// memory under key: for images whose access the caller checked itself
// (a playback's seek-bar previews).
func (p *Pipeline) Fetched(ctx context.Context, key string, fetch func(context.Context) ([]byte, error)) ([]byte, error) {
	if e, ok := p.cache.get(key); ok {
		return e.data, nil
	}
	raw, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, err := Reencode(raw, "image/jpeg")
	<-p.slots
	if err != nil {
		return nil, err
	}
	p.cache.put(key, entry{data: data, contentType: "image/jpeg"})
	return data, nil
}

// Remembered returns a JPEG fetch gets, as it is, kept in memory under
// key: for images fetch has made safe already (a paired server's preview
// sheets, which the engine re-encodes with Sheets).
func (p *Pipeline) Remembered(ctx context.Context, key string, fetch func(context.Context) ([]byte, error)) ([]byte, error) {
	if e, ok := p.cache.get(key); ok {
		return e.data, nil
	}
	data, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	p.cache.put(key, entry{data: data, contentType: "image/jpeg"})
	return data, nil
}
