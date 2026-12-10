package subtitles

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

// An MP4 cut short inside a box's 64-bit size (an interrupted copy) has no
// keyframes to read, said as such (the keeper records it once): it was
// io.EOF, "unreadable for now", read again at every pass.
func TestTruncatedMP4NoKeyframes(t *testing.T) {
	b := []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0,
		0, 0, 0, 1, 'm', 'd', 'a', 't', 0, 0}
	if _, err := Keyframes(context.Background(), bytes.NewReader(b), int64(len(b))); !errors.Is(err, ErrNoKeyframes) {
		t.Errorf("a truncated MP4: %v, want ErrNoKeyframes", err)
	}
}
