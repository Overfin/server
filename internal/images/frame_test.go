package images

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"runtime"
	"testing"
)

// Black is dark, one flat grey has no contrast, a checkerboard has both.
func TestLight(t *testing.T) {
	fill := func(f func(x, y int) uint8) image.Image {
		img := image.NewGray(image.Rect(0, 0, 8, 8))
		for y := range 8 {
			for x := range 8 {
				img.SetGray(x, y, color.Gray{Y: f(x, y)})
			}
		}
		return img
	}
	if m, d := light(fill(func(int, int) uint8 { return 0 })); m != 0 || d != 0 {
		t.Errorf("black: %v %v", m, d)
	}
	if m, d := light(fill(func(int, int) uint8 { return 128 })); m < 0.49 || m > 0.51 || d > 0.001 {
		t.Errorf("grey: %v %v", m, d)
	}
	if m, d := light(fill(func(x, y int) uint8 { return uint8(255 * ((x + y) % 2)) })); m < 0.49 || m > 0.51 || d < 0.49 {
		t.Errorf("checkerboard: %v %v", m, d)
	}
}

// The worker's small copy is checked before the backend decodes it: a
// worker taken over answering a small file whose header says 12000x12000
// made the backend allocate 137 MiB (4 GiB at 65535 a side).
func TestFrameChecksTheWorkersAnswer(t *testing.T) {
	var b bytes.Buffer
	g := image.NewGray(image.Rect(0, 0, 16, 16))
	jpeg.Encode(&b, g, nil)
	crafted := b.Bytes()
	i := bytes.Index(crafted, []byte{0xff, 0xc0}) // SOF0: height, then width
	crafted[i+5], crafted[i+6] = 12000>>8, 12000&0xff
	crafted[i+7], crafted[i+8] = 12000>>8, 12000&0xff
	old := transform
	SetTransformer(func(raw []byte, widths []int, ct string) ([][]byte, int, error) {
		return [][]byte{raw, crafted}, 16, nil
	})
	defer SetTransformer(old)
	p := New(1 << 20)
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	_, _, _, err := p.Frame(context.Background(), sizedJPEG(t, 16, 16))
	runtime.ReadMemStats(&m1)
	if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 20<<20 || !errors.Is(err, ErrUnsafe) {
		t.Errorf("allocated %d MiB, err %v", alloc>>20, err)
	}
}
