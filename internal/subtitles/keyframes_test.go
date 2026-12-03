package subtitles

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"syscall"
	"testing"
)

// A Matroska file's keyframes are its video track's cue points, in ms;
// another kind of file, or one cut short, has none read.
func TestKeyframes(t *testing.T) {
	ctx := context.Background()
	file := mkvFile(10, someLines, fileOptions{})
	got, err := Keyframes(ctx, bytes.NewReader(file), int64(len(file)))
	if err != nil || !slices.Equal(got, []int64{0, 3000, 6000, 9000}) {
		t.Fatalf("keyframes: %v %v", got, err)
	}
	if _, err := Keyframes(ctx, bytes.NewReader([]byte("RIFF....AVI LIST")), 16); !errors.Is(err, ErrNoKeyframes) {
		t.Errorf("not Matroska: %v", err)
	}
	cut := file[:60] // within its header
	if _, err := Keyframes(ctx, bytes.NewReader(cut), int64(len(cut))); !errors.Is(err, ErrNoKeyframes) {
		t.Errorf("cut short: %v", err)
	}
	// A read the file fails (a share gone for a moment) isn't a file
	// without keyframes: it's read again later.
	for _, at := range []int64{0, 60, int64(len(file)) - 20} {
		r := failingReader{r: bytes.NewReader(file), from: at}
		if _, err := Keyframes(ctx, r, int64(len(file))); err == nil || errors.Is(err, ErrNoKeyframes) || !errors.Is(err, syscall.EIO) {
			t.Errorf("a read failing from byte %d: %v", at, err)
		}
	}
}

// failingReader fails every read that reaches byte from with EIO.
type failingReader struct {
	r    *bytes.Reader
	from int64
}

func (f failingReader) ReadAt(b []byte, off int64) (int, error) {
	if off+int64(len(b)) > f.from {
		return 0, syscall.EIO
	}
	return f.r.ReadAt(b, off)
}

// Keyframes never panics on a damaged index.
func FuzzKeyframes(f *testing.F) {
	f.Add(mkvFile(4, someLines, fileOptions{}))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = Keyframes(context.Background(), bytes.NewReader(b), int64(len(b)))
	})
}
