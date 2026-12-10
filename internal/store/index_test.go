package store

import (
	"context"
	"testing"
	"time"
)

// An item's files are read alone.
func TestItemIndexFiles(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	if err := titleFiles(ctx, s, "lib", "Heat (1995)", []IndexFile{
		{Path: "/m/Heat (1995)/a.mkv", Size: 1, Modified: at, ItemID: "film", SourceID: "v1", AddedAt: at},
		{Path: "/m/Heat (1995)/b.mkv", Size: 2, Modified: at, ItemID: "film", SourceID: "v2", AddedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if err := titleFiles(ctx, s, "lib", "Up (2009)", []IndexFile{{Path: "/m/Up (2009)/up.mkv", Size: 3, Modified: at, ItemID: "other", SourceID: "o", AddedAt: at}}); err != nil {
		t.Fatal(err)
	}
	files, err := s.ItemIndexFiles(ctx, "film")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files["/m/Heat (1995)/b.mkv"].SourceID != "v2" || files["/m/Heat (1995)/a.mkv"].Size != 1 {
		t.Errorf("files: %+v", files)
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

// A series of the libraries is found by its TVDB ID (TMDB's link to it),
// and its episodes' files read with the season (TMDB's) each is in; a
// TVDB ID the libraries have no series of finds none.
func TestSeriesOfTVDBAndEpisodeFiles(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	for _, q := range []string{
		`INSERT INTO catalog_titles (kind, tmdb, name, overview, seen_at, tvdb) VALUES ('series', '209867', 'Frieren', '', 0, '424536'), ('series', '77', 'Elsewhere', '', 0, '88')`,
		`INSERT INTO catalog_items (id, kind, name, sort_name, rating, seen, tmdb) VALUES ('ser', 'series', 'Frieren', 'frieren', '', 0, '209867')`,
		`INSERT INTO catalog_items (id, kind, name, sort_name, rating, seen, series_id, season_number, episode_number) VALUES ('ep29', 'episode', 'North', 'north', '', 0, 'ser', 1, 29)`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := titleFiles(ctx, s, "lib", "Frieren (2023)", []IndexFile{
		{Path: "/m/Frieren (2023)/Season 2/Frieren - S02E01.mkv", Size: 1, Modified: at, ItemID: "ep29", SourceID: "v", AddedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SeriesOfTVDB(ctx, "424536"); got != "209867" || err != nil {
		t.Errorf("by TVDB: %q %v", got, err)
	}
	if got, err := s.SeriesOfTVDB(ctx, "88"); got != "" || err != nil {
		t.Errorf("not in the libraries: %q %v", got, err)
	}
	files, err := s.EpisodeFiles(ctx, "209867")
	if err != nil || len(files) != 1 || files[0].Season != 1 || files[0].Title != "Frieren (2023)" {
		t.Errorf("files: %+v %v", files, err)
	}
}

// titleFiles replaces a title folder's files, as indexing does.
func titleFiles(ctx context.Context, s *Store, library, title string, files []IndexFile) error {
	return s.WriteIndex(ctx, IndexWrite{Library: library, Titles: []TitleFiles{{Title: title, Files: files}}, At: time.Now()})
}
