package index

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/C0PT3R/reelid/analyse"
	rtmdb "github.com/C0PT3R/reelid/tmdb"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/walk"
)

// fakeTMDB knows a film (Heat, 949) and a series (Dark, 70523, one season
// of three episodes, IDs 5001 to 5003).
type fakeTMDB struct {
	english int
	merged  bool   // TMDB merged Heat (949) into 950
	failing string // a search whose query holds it fails (TMDB out of reach)
}

func (f *fakeTMDB) Search(_ context.Context, kind rtmdb.Kind, query string, _ int) ([]rtmdb.Found, error) {
	switch {
	case f.failing != "" && strings.Contains(query, f.failing):
		return nil, errors.New("tmdb: 503")
	case kind == rtmdb.Movie && strings.Contains(query, "heat") && f.merged:
		return []rtmdb.Found{{ID: 950, Kind: rtmdb.Movie, Name: "Heat", OriginalName: "Heat", Year: 1995}}, nil
	case kind == rtmdb.Movie && strings.Contains(query, "heat"):
		return []rtmdb.Found{{ID: 949, Kind: rtmdb.Movie, Name: "Heat", OriginalName: "Heat", Year: 1995}}, nil
	case kind == rtmdb.TV && strings.Contains(query, "dark"):
		return []rtmdb.Found{{ID: 70523, Kind: rtmdb.TV, Name: "Dark", OriginalName: "Dark", Year: 2017}}, nil
	}
	return nil, nil
}

func (f fakeTMDB) Details(ctx context.Context, kind rtmdb.Kind, id int) (*rtmdb.Details, error) {
	switch {
	case kind == rtmdb.Movie && id == 950 && f.merged:
		return &rtmdb.Details{Found: rtmdb.Found{ID: 950, Kind: rtmdb.Movie, Name: "Heat", OriginalName: "Heat", Year: 1995}, Runtime: 170}, nil
	case kind == rtmdb.Movie && id == 949:
		return &rtmdb.Details{Found: rtmdb.Found{ID: 949, Kind: rtmdb.Movie, Name: "Heat", OriginalName: "Heat", Year: 1995}, Runtime: 170}, nil
	case kind == rtmdb.TV && id == 70523:
		return &rtmdb.Details{Found: rtmdb.Found{ID: 70523, Kind: rtmdb.TV, Name: "Dark", OriginalName: "Dark", Year: 2017},
			Seasons: []rtmdb.Season{{Number: 1, Episodes: 3}}}, nil
	}
	return nil, rtmdb.ErrNotFound
}

func (fakeTMDB) Season(_ context.Context, id, n int) ([]rtmdb.Episode, error) {
	if id != 70523 || n != 1 {
		return nil, rtmdb.ErrNotFound
	}
	return []rtmdb.Episode{{ID: 5001, Number: 1, Name: "Secrets", Runtime: 50}, {ID: 5002, Number: 2, Name: "Lies", Runtime: 50},
		{ID: 5003, Number: 3, Name: "Past and Present", Runtime: 50}}, nil
}

func (fakeTMDB) FindIMDb(context.Context, string) ([]rtmdb.Found, error) { return nil, nil }
func (fakeTMDB) Orders(context.Context, int) ([]rtmdb.Order, error)      { return nil, nil }
func (fakeTMDB) OrderSeasons(context.Context, string) ([]rtmdb.OrderSeason, error) {
	return nil, rtmdb.ErrNotFound
}
func (f *fakeTMDB) EnsureEnglish(context.Context, int, int) error { f.english++; return nil }

const root = "/media/lib"

func file(rel string) walk.File {
	return walk.File{Library: "lib", Root: root, Rel: rel, Size: 1000, Mod: time.Unix(1_700_000_000, 0)}
}

func setup(t *testing.T) (*Builder, *store.Store) {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{4}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Builder{DB: st, Source: &fakeTMDB{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, st
}

func change(files ...walk.File) walk.Change {
	titles := map[string]bool{}
	for _, f := range files {
		titles[f.Title()] = true
	}
	c := walk.Change{Library: walk.Library{ID: "lib", Folders: []string{root}}, Files: files}
	for t := range titles {
		c.Titles = append(c.Titles, t)
	}
	return c
}

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func items(t *testing.T, st *store.Store) map[string]store.IndexedItem {
	t.Helper()
	files, err := st.IndexFiles(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range files {
		ids = append(ids, f.ItemID)
	}
	got, err := st.IndexedItems(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A film and a series are indexed from their files: the film one item
// with its two versions; the series its series, season and episodes, each
// episode keyed by TMDB's ID of it; new items' IDs are 32 hexadecimal
// digits.
func TestBuildNew(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Heat (1995)/Heat (1995) Bluray-2160p.mkv"),
		file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv"), file("Dark (2017)/Season 1/Dark - S01E02 - Lies.mkv")))
	files, _ := st.IndexFiles(ctx, "", "")
	if len(files) != 4 {
		t.Fatalf("%d files", len(files))
	}
	film := files[root+"/Heat (1995)/Heat (1995) Bluray-1080p.mkv"]
	other := files[root+"/Heat (1995)/Heat (1995) Bluray-2160p.mkv"]
	if !hex32.MatchString(film.ItemID) || film.ItemID != other.ItemID || film.SourceID == other.SourceID || !hex32.MatchString(film.SourceID) {
		t.Errorf("film: %+v %+v", film, other)
	}
	got := items(t, st)
	if got[film.ItemID].TMDB != "949" || got[film.ItemID].Kind != "movie" {
		t.Errorf("film item: %+v", got[film.ItemID])
	}
	e1 := got[files[root+"/Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv"].ItemID]
	e2 := got[files[root+"/Dark (2017)/Season 1/Dark - S01E02 - Lies.mkv"].ItemID]
	if e1.Kind != "episode" || e1.SeriesID == "" || e1.SeriesID != e2.SeriesID || e1.SeasonID != e2.SeasonID || e1.Episode != 1 || e2.Episode != 2 ||
		e1.TMDB != "5001" {
		t.Errorf("episodes: %+v %+v", e1, e2)
	}
	keys, _ := st.TitleKeys(ctx, []string{e1.ID, film.ItemID})
	if keys[e1.ID] != "series/tmdb/70523/e5001" && keys[e1.ID] != "series/tmdb/70523/s1/e1" || keys[film.ItemID] != "movie/tmdb/949" {
		t.Errorf("title keys: %v", keys)
	}
}

// The halves of a double episode TMDB lists whole ("Secrets (1)" and
// "Secrets (2)" over TMDB's one "Secrets") are one version of it, in two
// parts; the next file, numbered one ahead, goes to its own episode by its
// name.
func TestBuildHalves(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	p := func(s string) walk.File { return file("Dark (2017)/Season 1/Dark - " + s + ".mkv") }
	b.Changed(ctx, change(p("S01E01 - Secrets (1)"), p("S01E02 - Secrets (2)"), p("S01E03 - Lies")))
	files, _ := st.IndexFiles(ctx, "", "")
	one, two, lies := files[p("S01E01 - Secrets (1)").Path()], files[p("S01E02 - Secrets (2)").Path()], files[p("S01E03 - Lies").Path()]
	if one.ItemID == "" || one.ItemID != two.ItemID || one.SourceID != two.SourceID {
		t.Errorf("halves: %+v %+v", one, two)
	}
	got := items(t, st)
	if got[one.ItemID].Episode != 1 || got[lies.ItemID].Episode != 2 || lies.ItemID == one.ItemID {
		t.Errorf("episodes: %+v %+v", got[one.ItemID], got[lies.ItemID])
	}
}

// A rebuild keeps a file's item and version, its series and season too;
// an upgraded file (a new one in the same folder) keeps the film's item;
// files gone take their items with them.
func TestBuildKeeps(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	filmPath := root + "/Heat (1995)/Heat (1995) Bluray-1080p.mkv"
	epPath := root + "/Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv"
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv")))
	files, _ := st.IndexFiles(ctx, "", "")
	jfFilm, jfSource, jfEp := files[filmPath].ItemID, files[filmPath].SourceID, files[epPath].ItemID
	got := items(t, st)
	jfSeries, jfSeason := got[jfEp].SeriesID, got[jfEp].SeasonID
	if jfFilm == "" || jfEp == "" || jfSeries == "" || jfSeason == "" {
		t.Fatalf("first build: %+v %+v", files, got)
	}

	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv")))
	files, _ = st.IndexFiles(ctx, "", "")
	if f := files[filmPath]; f.ItemID != jfFilm || f.SourceID != jfSource {
		t.Errorf("film not kept: %+v", f)
	}
	if f := files[epPath]; f.ItemID != jfEp {
		t.Errorf("episode not kept: %+v", f)
	}
	got = items(t, st)
	if e := got[jfEp]; e.SeriesID != jfSeries || e.SeasonID != jfSeason {
		t.Errorf("series or season not kept: %+v", e)
	}

	// An upgrade: another file in the film's folder, the first gone.
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Remux-2160p.mkv")))
	files, _ = st.IndexFiles(ctx, "", "")
	if f := files[root+"/Heat (1995)/Heat (1995) Remux-2160p.mkv"]; f.ItemID != jfFilm {
		t.Errorf("an upgraded file's item: %+v", f)
	}
	if _, ok := files[filmPath]; ok {
		t.Error("the replaced file stayed")
	}

	// The series' folder gone: its episode, season and series go.
	c := walk.Change{Library: walk.Library{ID: "lib", Folders: []string{root}}, Files: []walk.File{file("Heat (1995)/Heat (1995) Remux-2160p.mkv")},
		Titles: []string{"Dark (2017)"}}
	b.Changed(ctx, c)
	left, _ := st.IndexedItems(ctx, []string{jfEp, jfSeason, jfSeries, jfFilm})
	if len(left) != 1 || left[jfFilm].ID == "" {
		t.Errorf("left: %v", left)
	}
}

var _ = analyse.Key

// A film arriving in a folder holding another (a collection's) gets an
// item of its own: the one there keeps its item, which its file still
// names, and isn't the newcomer's TMDB hint.
func TestBuildKeepsBesideNewFilm(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	heat := root + "/Heat Collection/Heat (1995).mkv"
	b.Changed(ctx, change(file("Heat Collection/Heat (1995).mkv")))
	files, _ := st.IndexFiles(ctx, "", "")
	was := files[heat].ItemID
	if was == "" {
		t.Fatalf("first build: %+v", files)
	}
	b.Changed(ctx, change(file("Heat Collection/Heat (1995).mkv"), file("Heat Collection/Alpha (1990).mkv")))
	files, _ = st.IndexFiles(ctx, "", "")
	alpha := files[root+"/Heat Collection/Alpha (1990).mkv"].ItemID
	if files[heat].ItemID != was {
		t.Errorf("Heat's item %q, was %q (Alpha's %q)", files[heat].ItemID, was, alpha)
	}
	if alpha == "" || alpha == was {
		t.Errorf("Alpha's item %q", alpha)
	}
	if got := items(t, st)[alpha]; got.TMDB != "" {
		t.Errorf("Alpha taken for TMDB %q", got.TMDB)
	}
}

// A film's match is kept as reelid made it; TMDB merging its title into
// another, Rematch matches its folder again, the removed ID no hint, and
// the film is taken for the one that took over, its item kept.
func TestRematch(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	heat := file("Heat (1995)/Heat (1995) Bluray-1080p.mkv")
	b.Files = func(string) []walk.File { return []walk.File{heat} }
	b.Changed(ctx, change(heat))
	files, _ := st.IndexFiles(ctx, "", "")
	film := files[root+"/Heat (1995)/Heat (1995) Bluray-1080p.mkv"].ItemID
	if m, ok, err := st.MatchOf(ctx, film); err != nil || !ok || m.TMDB != "949" || len(m.Candidates) == 0 {
		t.Fatalf("match: %+v %v %v", m, ok, err)
	}
	if err := st.PutMediaLibrary(ctx, store.MediaLibrary{ID: "lib", Name: "Films", Kind: "films", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	b.Source.(*fakeTMDB).merged = true
	if err := st.SetGone(ctx, "movie", "949", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := b.Rematch(ctx, []string{film}); err != nil {
		t.Fatal(err)
	}
	got := items(t, st)
	if got[film].TMDB != "950" {
		t.Errorf("after the merge: %+v", got[film])
	}
	if keys, _ := st.TitleKeys(ctx, []string{film}); keys[film] != "movie/tmdb/950" {
		t.Errorf("key: %v", keys)
	}
}

// realFile writes a file of its own bytes under dir and returns it as
// the walk finds it.
func realFile(t *testing.T, dir, rel, content string) walk.File {
	t.Helper()
	p := filepath.Join(dir, rel)
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	return walk.File{Library: "lib", Root: dir, Rel: rel, Size: info.Size(), Mod: info.ModTime()}
}

// fingerprinted keeps a version's fingerprint as the keepers do.
func fingerprinted(t *testing.T, st *store.Store, dir string, f walk.File, item, source string) {
	t.Helper()
	if _, err := (files.Cache{DB: st}).Fingerprint(context.Background(), item, source, open(t, dir, f), time.Now()); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string, f walk.File) *files.File {
	t.Helper()
	file, err := files.NewLibraries([]string{dir}).Open(f.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func changeIn(dir string, titles []string, fs ...walk.File) walk.Change {
	return walk.Change{Library: walk.Library{ID: "lib", Folders: []string{dir}}, Files: fs, Titles: titles}
}

// A file moved to another folder keeps its item and version: seen in the
// same pass as it left, or in a later one (its item gone meanwhile).
func TestMoved(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	heat := realFile(t, dir, "Heat (1995)/Heat (1995) Bluray-1080p.mkv", "the film heat")
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)"}, heat))
	rows, _ := st.IndexFiles(ctx, "", "")
	before := rows[heat.Path()]
	fingerprinted(t, st, dir, heat, before.ItemID, before.SourceID)

	// Moved to another folder, seen in the same pass.
	moved := realFile(t, dir, "Heat 1995/Heat (1995) Bluray-1080p.mkv", "the film heat")
	os.RemoveAll(filepath.Join(dir, "Heat (1995)"))
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)", "Heat 1995"}, moved))
	rows, _ = st.IndexFiles(ctx, "", "")
	if r := rows[moved.Path()]; r.ItemID != before.ItemID || r.SourceID != before.SourceID || r.Fingerprint == "" {
		t.Fatalf("moved in one pass: %+v, was %+v", r, before)
	}

	// Gone in one pass, found in another.
	b.Changed(ctx, changeIn(dir, []string{"Heat 1995"}))
	if got := items(t, st); len(got) != 0 {
		t.Fatalf("left: %v", got)
	}
	again := realFile(t, dir, "Heat/Heat (1995) Bluray-1080p.mkv", "the film heat")
	b.Changed(ctx, changeIn(dir, []string{"Heat"}, again))
	rows, _ = st.IndexFiles(ctx, "", "")
	if r := rows[again.Path()]; r.ItemID != before.ItemID || r.SourceID != before.SourceID {
		t.Errorf("found again later: %+v, was %+v", r, before)
	}
	// Another file with another content: a new item.
	other := realFile(t, dir, "Up (2009)/Up (2009).mkv", "another film")
	b.Changed(ctx, changeIn(dir, []string{"Up (2009)"}, other))
	rows, _ = st.IndexFiles(ctx, "", "")
	if r := rows[other.Path()]; r.ItemID == before.ItemID {
		t.Error("another file took the moved one's item")
	}
}

// A title TMDB can't be asked about is left as it was, the rest of the
// change indexed; it's tried again with the library's next change, or
// told again by the walker (Again).
func TestMatchFailedKept(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv")))
	before, _ := st.IndexFiles(ctx, "lib", "Dark (2017)")
	b.Source.(*fakeTMDB).failing = "dark"
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"),
		file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv"), file("Dark (2017)/Season 1/Dark - S01E02 - Lies.mkv")))
	if heat, _ := st.IndexFiles(ctx, "lib", "Heat (1995)"); len(heat) != 1 {
		t.Fatalf("the rest of the change wasn't indexed: %v", heat)
	}
	if dark, _ := st.IndexFiles(ctx, "lib", "Dark (2017)"); len(dark) != 1 || len(before) != 1 {
		t.Fatalf("the failed title wasn't left as it was: %v", dark)
	}
	if got := b.Again("lib"); !slices.Equal(got, []string{"Dark (2017)"}) {
		t.Fatalf("left for another try: %v", got)
	}
	// TMDB back: the next change (the walker's, telling Again) indexes it.
	b.Source.(*fakeTMDB).failing = ""
	c := change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"),
		file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv"), file("Dark (2017)/Season 1/Dark - S01E02 - Lies.mkv"))
	c.Titles = nil
	b.Changed(ctx, c)
	if dark, _ := st.IndexFiles(ctx, "lib", "Dark (2017)"); len(dark) != 2 {
		t.Errorf("tried again: %v", dark)
	}
	if got := b.Again("lib"); len(got) != 0 {
		t.Errorf("still left: %v", got)
	}
}

// After a whole walk (Complete), a title the index has that the walk
// didn't find goes (gone while Overfin was down); one still being
// written (Waiting) stays.
func TestCompleteWalk(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv")))
	c := change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"))
	c.Titles = []string{"Heat (1995)"}
	c.Complete, c.Waiting = true, []string{"Dark (2017)"}
	b.Changed(ctx, c)
	if files, _ := st.IndexFiles(ctx, "lib", "Dark (2017)"); len(files) != 1 {
		t.Errorf("a title still being written went: %v", files)
	}
	c.Waiting = nil
	b.Changed(ctx, c)
	if files, _ := st.IndexFiles(ctx, "lib", "Dark (2017)"); len(files) != 0 {
		t.Errorf("a title gone stayed: %v", files)
	}
	if files, _ := st.IndexFiles(ctx, "lib", "Heat (1995)"); len(files) != 1 {
		t.Errorf("the title there went: %v", files)
	}
}

// A subtitle file beside a film is kept with it, with what its name says.
func TestSubtitlesKept(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Heat (1995)/Heat (1995) Bluray-1080p.en.forced.srt")))
	files, _ := st.IndexFiles(ctx, "", "")
	f := files[root+"/Heat (1995)/Heat (1995) Bluray-1080p.mkv"]
	if len(files) != 1 || len(f.Subtitles) != 1 || f.Subtitles[0].Path != root+"/Heat (1995)/Heat (1995) Bluray-1080p.en.forced.srt" ||
		f.Subtitles[0].Language != "en" || !f.Subtitles[0].Forced {
		t.Errorf("files: %+v", files)
	}
}

// A library removed leaves the index with its items (Prune); the others
// stay; and its file, found again in another library, keeps its item and
// version, as a move does.
func TestPrune(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	gone, kept := t.TempDir(), t.TempDir()
	if err := st.PutMediaLibrary(ctx, store.MediaLibrary{ID: "kept", Name: "Kept", Kind: "films", Folders: []string{kept}}); err != nil {
		t.Fatal(err)
	}
	heat := realFile(t, gone, "Heat (1995)/Heat (1995) Bluray-1080p.mkv", "the film heat")
	b.Changed(ctx, changeIn(gone, []string{"Heat (1995)"}, heat))
	up := realFile(t, kept, "Up (2009)/Up (2009).mkv", "another film")
	up.Library = "kept"
	b.Changed(ctx, walk.Change{Library: walk.Library{ID: "kept", Folders: []string{kept}}, Files: []walk.File{up}, Titles: []string{"Up (2009)"}})
	rows, _ := st.IndexFiles(ctx, "", "")
	before := rows[heat.Path()]
	fingerprinted(t, st, gone, heat, before.ItemID, before.SourceID)
	if n := len(items(t, st)); n != 2 {
		t.Fatalf("before: %d items", n)
	}

	// "lib" isn't among the libraries: removed.
	if err := b.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	got := items(t, st)
	if len(got) != 1 {
		t.Fatalf("after: %v", got)
	}
	if _, ok := got[rows[up.Path()].ItemID]; !ok {
		t.Error("the kept library's film went")
	}
	if libs, _ := st.IndexLibraries(ctx); len(libs) != 1 || libs[0] != "kept" {
		t.Errorf("libraries indexed: %v", libs)
	}

	// The same file in the kept library: its item and version again.
	again := realFile(t, kept, "Heat (1995)/Heat (1995) Bluray-1080p.mkv", "the film heat")
	again.Library = "kept"
	b.Changed(ctx, walk.Change{Library: walk.Library{ID: "kept", Folders: []string{kept}}, Files: []walk.File{again}, Titles: []string{"Heat (1995)"}})
	rows, _ = st.IndexFiles(ctx, "", "")
	if r := rows[again.Path()]; r.ItemID != before.ItemID || r.SourceID != before.SourceID {
		t.Errorf("found again in another library: %+v, was %+v", r, before)
	}
	// Nothing left to prune: nothing changes.
	if err := b.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(items(t, st)); n != 2 {
		t.Errorf("a second prune: %d items", n)
	}
}
