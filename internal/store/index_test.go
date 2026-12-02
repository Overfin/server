package store

import (
	"context"
	"testing"
	"time"
)

// An item's files are read alone, with what Jellyfin knows of each it
// knows; JellyfinVersion maps a version to Jellyfin's by its file.
func TestItemIndexFiles(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	if err := s.SetTitleFiles(ctx, "lib", "Heat (1995)", []IndexFile{
		{Path: "/m/Heat (1995)/a.mkv", Size: 1, Modified: at, ItemID: "film", SourceID: "v1", AddedAt: at},
		{Path: "/m/Heat (1995)/b.mkv", Size: 2, Modified: at, ItemID: "film", SourceID: "v2", AddedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTitleFiles(ctx, "lib", "Up (2009)", []IndexFile{{Path: "/m/Up (2009)/up.mkv", Size: 3, Modified: at, ItemID: "other", SourceID: "o", AddedAt: at}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJellyfinFiles(ctx, []JellyfinFile{{Path: "/m/Heat (1995)/a.mkv", ItemID: "jf1", SourceID: "jfs1", File: []byte(`{"Container":"mkv"}`)}}); err != nil {
		t.Fatal(err)
	}
	files, jf, err := s.ItemIndexFiles(ctx, "film")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files["/m/Heat (1995)/b.mkv"].SourceID != "v2" || files["/m/Heat (1995)/a.mkv"].Size != 1 {
		t.Errorf("files: %+v", files)
	}
	if len(jf) != 1 || jf["/m/Heat (1995)/a.mkv"].ItemID != "jf1" || string(jf["/m/Heat (1995)/a.mkv"].File) != `{"Container":"mkv"}` {
		t.Errorf("Jellyfin's: %+v", jf)
	}
	if item, source, ok, err := s.JellyfinVersion(ctx, "film", "v1"); err != nil || !ok || item != "jf1" || source != "jfs1" {
		t.Errorf("Jellyfin's version: %s %s %v %v", item, source, ok, err)
	}
	if _, _, ok, _ := s.JellyfinVersion(ctx, "film", "v2"); ok {
		t.Error("a file Jellyfin doesn't know mapped")
	}
}

// A season's English names land on their episodes by TMDB's ID of each,
// whatever numbers the season kept gives them.
func TestSeasonEnglishNamesByID(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.SetSeason(ctx, "2612", Season{Number: 14, Name: "Saison 14", Episodes: []Episode{
		{Number: 18, ID: 1544510, Name: "Épisode 18"}, {Number: 19, ID: 1560030, Name: "Épisode 19"},
	}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// TMDB now numbers them 19 and 20: the names follow the IDs.
	if err := s.SetSeasonEnglishNames(ctx, "2612", 14, map[int]string{1544510: "Blood and Water", 1560030: "Storm Surge"}); err != nil {
		t.Fatal(err)
	}
	eps, _, err := s.MatchSeasonOf(ctx, "2612", 14)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	for _, e := range eps {
		got[e.ID] = e.NameEn
	}
	if got[1544510] != "Blood and Water" || got[1560030] != "Storm Surge" {
		t.Errorf("names: %v", got)
	}
}

// A file's keyframes are kept by fingerprint and read back as they were;
// a file without them is kept as read, with none.
func TestKeyframesKept(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, ok, _ := s.Keyframes(ctx, "fp1"); ok {
		t.Fatal("read before being kept")
	}
	want := []int64{0, 4171, 8342, 2_600_000}
	if err := s.SetKeyframes(ctx, "fp1", want, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.SetKeyframes(ctx, "fp2", nil, time.Now())
	got, ok, err := s.Keyframes(ctx, "fp1")
	if err != nil || !ok || len(got) != 4 || got[3] != 2_600_000 || got[1] != 4171 {
		t.Errorf("fp1: %v %v %v", got, ok, err)
	}
	if got, ok, _ := s.Keyframes(ctx, "fp2"); !ok || len(got) != 0 {
		t.Errorf("fp2: %v %v", got, ok)
	}
	if read, _ := s.KeyframesRead(ctx); !read["fp1"] || !read["fp2"] || len(read) != 2 {
		t.Errorf("read: %v", read)
	}
	if err := s.SetKeyframes(ctx, "fp3", []int64{5, 1}, time.Now()); err == nil {
		t.Error("unsorted kept")
	}
	s.ForgetKeyframes(ctx)
	if read, _ := s.KeyframesRead(ctx); len(read) != 0 {
		t.Errorf("kept without a copy: %v", read)
	}
}
