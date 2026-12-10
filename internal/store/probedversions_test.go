package store

import (
	"context"
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
)

// Marks read only files the copy index found a video in, each with the
// fingerprint probed: never one that sniffed as audio (an MP3's ID3 tag
// may head a concat script that ffmpeg, unforced, would follow), nor a
// copy kept minimal.
func TestProbedVersionsVideoOnly(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	if err := s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "movie", Name: "F", SortName: "f", TMDB: "7"},
		{ID: id(1), Kind: "movie", Name: "G", SortName: "g", TMDB: "8"},
		{ID: id(2), Kind: "movie", Name: "H", SortName: "h", TMDB: "9"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	video := probedCopy(id(0), id(0), "vfilm", 1080)
	video.Fingerprint = "1-" + strings.Repeat("b", 32)
	audio := probedCopy(id(1), id(1), "vaudio", 1080)
	audio.Facts = wire.Copy{MediaType: "audio/mpeg", Size: 100, DurationMs: 5000, AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "mp3"}}}
	minimal := probedCopy(id(2), id(2), "vmin", 1080)
	minimal.Minimal = true
	for _, c := range []IndexedCopy{video, audio, minimal} {
		if err := s.PutCopy(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ProbedVersions(ctx)
	if err != nil || len(got) != 1 || got[Version{ItemID: id(0), SourceID: id(0)}] != video.Fingerprint {
		t.Fatalf("probed versions: %v %v", got, err)
	}
}
