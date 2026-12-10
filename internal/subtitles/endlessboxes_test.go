package subtitles

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// boxes is a file of size bytes, after head, of the same 8-byte box or
// chunk over and over, as a crafted file can be; nothing is held.
type boxes struct {
	head []byte
	box  [8]byte
}

func (b boxes) ReadAt(p []byte, off int64) (int, error) {
	for i := range p {
		if o := off + int64(i); o < int64(len(b.head)) {
			p[i] = b.head[o]
		} else {
			p[i] = b.box[(o-int64(len(b.head)))%8]
		}
	}
	return len(p), nil
}

// A file of endless tiny boxes (MP4) or empty chunks (AVI) is one read
// each: the time limit ends reading it.
func TestEndlessBoxesEndWithTheContext(t *testing.T) {
	size := int64(1) << 40
	avi := boxes{head: []byte("RIFF\xff\xff\xff\xffAVI "), box: [8]byte{'J', 'U', 'N', 'K'}}
	mp4 := boxes{box: [8]byte{0, 0, 0, 8, 'f', 'r', 'e', 'e'}}
	binary.LittleEndian.PutUint32(avi.box[4:], 0)
	for name, f := range map[string]boxes{"mp4": mp4, "avi": avi} {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		done := make(chan error, 1)
		go func() { _, err := Keyframes(ctx, f, size); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still reading 5 s on", name)
		}
		cancel()
	}
}
