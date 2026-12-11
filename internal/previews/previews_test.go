package previews

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/C0PT3R/reelmark"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/mediatest"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// solid is a small JPEG of one color.
func solid(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

// Thumbnails go on whole sheets, in order, the last one too (black where
// it has none); the set says how many and how big.
func TestTile(t *testing.T) {
	frames, out := t.TempDir(), t.TempDir()
	for i := 1; i <= 7; i++ {
		writeFile(t, filepath.Join(frames, strconv.Itoa(100000 + i)[1:]+".jpg"), solid(t, 16, 9, color.Gray{Y: uint8(30 * i)}))
	}
	f := Format{Width: 16, Columns: 2, Rows: 2, IntervalMs: 10_000, Quality: 90}
	set, err := tile(frames, out, f)
	if err != nil {
		t.Fatal(err)
	}
	if set != (Set{Width: 16, Height: 9, Columns: 2, Rows: 2, Count: 7, IntervalMs: 10_000}) || set.Sheets() != 2 {
		t.Fatalf("set: %+v", set)
	}
	for n := range 2 {
		b, err := os.ReadFile(filepath.Join(out, strconv.Itoa(n)+".jpg"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil || img.Bounds().Dx() != 32 || img.Bounds().Dy() != 18 {
			t.Fatalf("sheet %d: %v %v", n, img.Bounds(), err)
		}
	}
}

// The store keeps a set whole, gives its sheets back, lists it and
// removes it; nothing outside a fingerprint's folder is reachable.
func TestStore(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const fp = "1a-0123456789abcdef0123456789abcdef"
	made, _ := s.making()
	writeFile(t, filepath.Join(made, "0.jpg"), []byte("sheet"))
	set := Set{Width: 320, Height: 180, Columns: 10, Rows: 10, Count: 42, IntervalMs: 10_000}
	if err := s.put(fp, set, made); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Get(fp); !ok || got != set {
		t.Fatalf("get: %+v %v", got, ok)
	}
	if b, err := s.Sheet(fp, 0); err != nil || string(b) != "sheet" {
		t.Errorf("sheet 0: %q %v", b, err)
	}
	if _, err := s.Sheet(fp, 1); err == nil {
		t.Error("a sheet past the set")
	}
	if _, err := s.Sheet("../../etc", 0); err == nil {
		t.Error("not a fingerprint, read")
	}
	if all, _ := s.All(); !slices.Equal(all, []string{fp}) {
		t.Errorf("all: %v", all)
	}
	s.Remove(fp)
	if _, ok := s.Get(fp); ok {
		t.Error("kept after removal")
	}
}

// testVideo makes a short video with ffmpeg; the test is skipped without
// it.
func testVideo(t *testing.T, path string, seconds int) string {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10",
		"-t", strconv.Itoa(seconds), "-g", "20", "-c:v", "libx264", "-preset", "ultrafast", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make a test video: %v %s", err, out)
	}
	return ff
}

// ffmpeg makes the thumbnails of a real video, one every interval; a GPU
// that fails falls back on the processor; a file that isn't a video fails.
func TestMake(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "film.mkv")
	ff := testVideo(t, video, 25)
	s, _ := NewStore(filepath.Join(dir, "store"))
	m := Maker{FFmpeg: ff, Hardware: []string{"-hwaccel", "no-such-accel"}, Busy: func() bool { return false }, Every: 50 * time.Millisecond}
	f := Format{Width: 160, Columns: 2, Rows: 2, IntervalMs: 5000, Quality: 80}
	set, err := m.Make(context.Background(), s, "1a-0123456789abcdef0123456789abcdef", open(t, video), f)
	if err != nil {
		t.Fatal(err)
	}
	if set.Width != 160 || set.Height != 90 || set.Count < 5 || set.Count > 6 || set.Sheets() != 2 {
		t.Errorf("set: %+v", set)
	}
	// The key frames' darkness, kept with the set, is what reelmark
	// measures of them.
	w, err := reelmark.Tools{FFmpeg: ff}.ReadWindow(context.Background(), video, reelmark.Probe{HasVideo: true}, 0, 25_000)
	if err != nil {
		t.Fatal(err)
	}
	if dark := s.Dark("1a-0123456789abcdef0123456789abcdef"); len(dark) != 13 || !slices.Equal(dark, w.Frames) {
		t.Errorf("dark %v\nreelmark's %v", dark, w.Frames)
	}
	writeFile(t, filepath.Join(dir, "text.mkv"), []byte("not a video"))
	if _, err := m.Make(context.Background(), s, "1b-0123456789abcdef0123456789abcdef", open(t, filepath.Join(dir, "text.mkv")), f); err == nil {
		t.Error("made previews of a text")
	}
	// A "film" that's a concat list naming a link, next to it, to a video
	// outside the library: ffmpeg isn't let follow it.
	lib := filepath.Join(dir, "lib")
	writeFile(t, filepath.Join(lib, "list.mkv"), []byte("ffconcat version 1.0\nfile link.mkv\n"))
	if err := os.Symlink(video, filepath.Join(lib, "link.mkv")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Make(context.Background(), s, "1c-0123456789abcdef0123456789abcdef", open(t, filepath.Join(lib, "list.mkv")), f); err == nil {
		t.Error("made previews of the file a concat list names")
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "store", ".making")); len(left) != 0 {
		t.Errorf("left half made: %v", left)
	}
}

// open opens a test file, closed at the test's end.
func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// fakeFiles is the libraries as the index lists them.
type fakeFiles []media.VideoFile

func (f fakeFiles) list(_ context.Context, each func(media.VideoFile) bool) error {
	for _, v := range f {
		if !each(v) {
			return nil
		}
	}
	return nil
}

// A pass: a file without previews gets them made (only with previews
// on), its copy shares them; a file that fails waits; previews no file
// has go after a week.
func TestKeeperPass(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	box, err := seal.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, filepath.Join(dir, "overfin.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mediaDir := filepath.Join(dir, "media")
	ff := testVideo(t, filepath.Join(mediaDir, "new.mkv"), 12)
	data, _ := os.ReadFile(filepath.Join(mediaDir, "new.mkv"))
	writeFile(t, filepath.Join(mediaDir, "copy", "new.mkv"), data)
	writeFile(t, filepath.Join(mediaDir, "old.mkv"), append(slices.Clone(data), 'x')) // another file
	writeFile(t, filepath.Join(mediaDir, "broken.mkv"), []byte("not a video"))
	const old = "00027710370fdf733c764e3e7401f44e"
	list := fakeFiles{
		{ItemID: old, SourceID: old, Path: filepath.Join(mediaDir, "old.mkv")},
		{ItemID: "11111111111111111111111111111111", SourceID: "11111111111111111111111111111111", Path: filepath.Join(mediaDir, "new.mkv")},
		{ItemID: "22222222222222222222222222222222", SourceID: "22222222222222222222222222222222", Path: filepath.Join(mediaDir, "copy", "new.mkv")},
		{ItemID: "33333333333333333333333333333333", SourceID: "33333333333333333333333333333333", Path: filepath.Join(mediaDir, "broken.mkv")},
	}
	st, _ := NewStore(filepath.Join(dir, "previews"))
	on := false
	now := time.Now()
	k := &Keeper{Store: st, DB: db, Format: Format{Width: 320, Columns: 10, Rows: 10, IntervalMs: 5000, Quality: 80},
		Files: fakeFiles(list).list, Libraries: func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{mediaDir}), nil },
		Every: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		On:    func(context.Context) (bool, error) { return on, nil },
		Maker: Maker{FFmpeg: ff, Busy: func() bool { return false }}, now: func() time.Time { return now }}
	// Made is told of the first set at once, while the pass goes on to
	// the next file, then at the pass's end of the rest (the clock not
	// moving: less than tellEvery between them).
	told, setsWhenFirstTold := 0, -1
	k.Made = func() {
		told++
		if told == 1 {
			setsWhenFirstTold = 0
			for _, id := range []string{old, "11111111111111111111111111111111"} {
				if _, _, ok := k.ForVersion(ctx, id, id); ok {
					setsWhenFirstTold++
				}
			}
		}
	}

	// Off: nothing is made.
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if told != 0 {
		t.Errorf("told %d times while off", told)
	}
	if _, _, ok := k.ForVersion(ctx, "11111111111111111111111111111111", "11111111111111111111111111111111"); ok {
		t.Error("made while off")
	}

	// On: the new one is made, its copy shares them, the broken one fails.
	on, now = true, now.Add(10*time.Minute)
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	fpNew, set, ok := k.ForVersion(ctx, "11111111111111111111111111111111", "11111111111111111111111111111111")
	if !ok || set.Count < 2 {
		t.Fatalf("not made: %+v %v", set, ok)
	}
	// The copy index is told, so players get them now: of the first
	// set before the second is made, of the second at the end.
	if told != 2 || setsWhenFirstTold != 1 {
		t.Errorf("told %d times, the first with %d sets made", told, setsWhenFirstTold)
	}
	fpOld, _, ok := k.ForVersion(ctx, old, old)
	if !ok {
		t.Fatal("the old one's not made")
	}
	if fp2, _, ok := k.ForVersion(ctx, "22222222222222222222222222222222", "22222222222222222222222222222222"); !ok || fp2 != fpNew {
		t.Errorf("the copy: %v %v", fp2, ok)
	}
	// The broken one failed: suspected, not yet recorded.
	if failed, _ := db.PreviewsFailedSince(ctx, now.Add(-time.Hour)); len(failed) != 0 {
		t.Errorf("failed once: %v", failed)
	}

	// The old file gone: its previews stay a week, then go. The broken
	// one fails again: recorded.
	k.Files, now = fakeFiles(list[1:]).list, now.Add(10*time.Minute)
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if failed, _ := db.PreviewsFailedSince(ctx, now.Add(-time.Hour)); len(failed) != 1 {
		t.Errorf("failed twice: %v", failed)
	}
	if _, ok := st.Get(fpOld); !ok {
		t.Error("gone at once")
	}
	now = now.Add(8 * 24 * time.Hour)
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Get(fpOld); ok {
		t.Error("kept after a week")
	}
	if _, ok := st.Get(fpNew); !ok {
		t.Error("a file's previews deleted")
	}
}

// A failed pass is tried again soon, not an
// Every later.
func TestKeeperRetriesFailedPass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tries := make(chan struct{}, 10)
	k := &Keeper{Store: st, Every: time.Hour, retry: 10 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		On: func(context.Context) (bool, error) {
			tries <- struct{}{}
			return false, context.DeadlineExceeded
		}}
	go k.Run(ctx)
	for i := range 2 {
		select {
		case <-tries:
		case <-time.After(5 * time.Second):
			t.Fatalf("pass %d never came", i+1)
		}
	}
}

// A film whose cover picture ffmpeg lists before its picture gets
// previews of the film, not of the cover.
func TestMakeSkipsTheCover(t *testing.T) {
	dir := t.TempDir()
	video := mediatest.CoverFirst(t, dir, 25)
	s, _ := NewStore(filepath.Join(dir, "store"))
	m := Maker{FFmpeg: "ffmpeg", Busy: func() bool { return false }, Every: 50 * time.Millisecond}
	set, err := m.Make(context.Background(), s, "1a-0123456789abcdef0123456789abcdef", open(t, video), Format{Width: 160, Columns: 2, Rows: 2, IntervalMs: 5000, Quality: 80})
	if err != nil {
		t.Fatal(err)
	}
	if set.Height != 90 || set.Count < 5 {
		t.Errorf("set: %+v", set)
	}
}
