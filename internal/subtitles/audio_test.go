package subtitles

import (
	"bytes"
	"context"
	"testing"
)

// An audio track that ends before the picture: a block at or after a
// time is found from the cluster the index lists before it; past the
// last one, none; not an audio track, not read.
func TestAudioFrom(t *testing.T) {
	var lines []line
	for c := range 6 { // audio in the first 6 of 10 clusters, at c + 0.1 s
		lines = append(lines, line{c, 100, "x"})
	}
	file := mkvFile(10, lines, fileOptions{codec: "A_AC3", trackType: audioTrackType})
	r := bytes.NewReader(file)
	for _, c := range []struct {
		from float64
		want bool
	}{{0, true}, {3.05, true}, {5.1, true}, {5.15, false}, {9, false}} {
		got, err := AudioFrom(context.Background(), r, int64(len(file)), 1, c.from)
		if err != nil || got != c.want {
			t.Errorf("from %.2f: %v, %v; want %v", c.from, got, err, c.want)
		}
	}
	if _, err := AudioFrom(context.Background(), r, int64(len(file)), 0, 0); err == nil {
		t.Error("the video track was read as audio")
	}
	subs := mkvFile(10, lines, fileOptions{})
	if _, err := AudioFrom(context.Background(), bytes.NewReader(subs), int64(len(subs)), 1, 0); err == nil {
		t.Error("a subtitle track was read as audio")
	}
	if _, err := AudioFrom(context.Background(), bytes.NewReader([]byte("not matroska")), 12, 1, 0); err == nil {
		t.Error("not Matroska, read")
	}
}
