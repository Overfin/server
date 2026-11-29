package images

import (
	"bytes"
	"image"
)

// Sheets re-encodes preview sheets for the federation engine (its
// SheetEncoder): a paired server's, and this server's own before they
// leave. A sheet is untrusted like any image from outside, so it's made
// the way they all are (transform: in a worker on the backend, with its
// memory and time limits), in one of the pipeline's decode slots (P's,
// when set); never resized (SECURITY.md rule 16).
type Sheets struct{ P *Pipeline }

// Reencode checks a sheet from its header, a JPEG no larger than
// maxWidth by maxHeight, then decodes it and encodes it again as JPEG.
// ErrUnsafe for anything else.
func (s Sheets) Reencode(sheet []byte, maxWidth, maxHeight int) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(sheet))
	if err != nil || format != "jpeg" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxWidth || cfg.Height > maxHeight {
		return nil, ErrUnsafe
	}
	// The engine gives no context: a sheet waits for its slot, and the
	// worker's time limit bounds how long it holds it.
	if s.P != nil {
		s.P.slots <- struct{}{}
		defer func() { <-s.P.slots }()
	}
	outs, _, err := transform(sheet, []int{0}, "image/jpeg")
	if err != nil {
		return nil, err
	}
	return outs[0], nil
}
