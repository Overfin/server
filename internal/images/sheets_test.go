package images

import (
	"errors"
	"testing"
)

// Preview sheets for the federation engine are made the way every image
// is (transform: the worker pool on the backend), never decoded where
// they're asked; only JPEGs within the layout, never resized.
func TestSheetsInTransform(t *testing.T) {
	calls := 0
	old := transform
	SetTransformer(func(raw []byte, widths []int, contentType string) ([][]byte, int, error) {
		calls++
		if len(widths) != 1 || widths[0] != 0 || contentType != "image/jpeg" {
			t.Errorf("asked %v as %s", widths, contentType)
		}
		return InProcess(raw, widths, contentType)
	})
	t.Cleanup(func() { SetTransformer(old) })
	s := Sheets{P: New(nil, 1<<20)}
	out, err := s.Reencode(sizedJPEG(t, 320, 180), 320, 180)
	if err != nil || width(t, out) != 320 {
		t.Fatalf("a sheet: %v", err)
	}
	if calls != 1 {
		t.Errorf("transform called %d times", calls)
	}
	for name, sheet := range map[string][]byte{
		"larger than the layout": sizedJPEG(t, 321, 180),
		"a PNG":                  testPicture(t, 320, 180),
		"not an image":           []byte("hello"),
	} {
		if _, err := s.Reencode(sheet, 320, 180); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if calls != 1 {
		t.Errorf("refused sheets reached transform: %d calls", calls)
	}
}
