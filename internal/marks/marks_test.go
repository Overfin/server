package marks

import (
	"image"
	"image/color"
	"slices"
	"testing"

	"github.com/C0PT3R/reelmark"
	"github.com/overfin/server/internal/store"
)

func ep(fp, item, season string, n int, sources ...string) *file {
	f := &file{fp: fp, path: "/m/" + fp, item: item, kind: "episode", season: season, episode: n}
	if len(sources) == 0 {
		sources = []string{item}
	}
	for _, s := range sources {
		f.versions = append(f.versions, store.Version{ItemID: item, SourceID: s})
	}
	return f
}

func fps(fs []*file) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.fp)
	}
	return out
}

// A film alone; a season's episodes together, in episode order; an
// episode's second version compared with the others, never with its twin.
func TestUnits(t *testing.T) {
	film := &file{fp: "film", path: "/m/film", item: "f", kind: "movie", versions: []store.Version{{ItemID: "f", SourceID: "f"}}}
	e2 := ep("e2", "i2", "s1", 2)
	e1 := ep("e1", "i1", "s1", 1)
	e1b := ep("e1b", "i1", "s1", 1, "other")
	e3 := ep("e3", "i3", "s1", 3)
	us := units([]*file{e2, film, e1b, e3, e1})
	if len(us) != 3 {
		t.Fatalf("%d units", len(us))
	}
	if !us[0].film || us[0].basis != detected("film", reelmark.DetectionVersion) || !us[0].targets["film"] {
		t.Errorf("film: %+v", us[0])
	}
	if got := fps(us[1].compare); !slices.Equal(got, []string{"e1", "e2", "e3"}) || len(us[1].targets) != 3 || us[1].targets["e1b"] {
		t.Errorf("season: %v %v", got, us[1].targets)
	}
	if got := fps(us[2].compare); !slices.Equal(got, []string{"e1b", "e2", "e3"}) || len(us[2].targets) != 1 || !us[2].targets["e1b"] {
		t.Errorf("second version: %v %v", got, us[2].targets)
	}
	// A season that gains a file is marked again: another basis.
	before := us[1].basis
	e4 := ep("e4", "i4", "s1", 4)
	if again := units([]*file{e1, e2, e3, e4}); again[0].basis == before {
		t.Error("same basis with a new episode")
	}
	if again := units([]*file{e3, e2, e1}); again[0].basis != before {
		t.Error("another basis for the same season")
	}
}

// Overfin's own pictures are hashed as reelmark hashes.
func TestHashGrey(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 9, 8))
	raw := make([]byte, 72)
	for i := range raw {
		raw[i] = byte((i * 37) % 251)
		img.SetGray(i%9, i/9, color.Gray{Y: raw[i]})
	}
	if hashGrey(raw) != reelmark.HashPicture(img) {
		t.Errorf("%x, reelmark %x", hashGrey(raw), reelmark.HashPicture(img))
	}
}

// reelmark's segments as copy segments: in order, bad ones dropped.
func TestSegments(t *testing.T) {
	got := segments([]reelmark.Segment{{Kind: reelmark.Outro, StartMs: 1_200_000, EndMs: 1_260_000},
		{Kind: reelmark.Intro, StartMs: 30_000, EndMs: 120_000}, {Kind: reelmark.Recap, StartMs: 5, EndMs: 5}})
	if len(got) != 2 || got[0].Kind != "intro" || got[1].Kind != "outro" || got[1].EndMs != 1_260_000 {
		t.Errorf("%+v", got)
	}
	if got := segments(nil); got == nil || len(got) != 0 {
		t.Error("none should be an empty list")
	}
}

// reelmark's detection version is in the basis from version 2 on: files
// are marked again when it changes, and nothing is for version 1.
func TestDetected(t *testing.T) {
	if got := detected("abc", 1); got != "abc" {
		t.Errorf("version 1: %q", got)
	}
	if got := detected("abc", 2); got != "abc.d2" || got == detected("abc", 3) {
		t.Errorf("version 2: %q", got)
	}
}
