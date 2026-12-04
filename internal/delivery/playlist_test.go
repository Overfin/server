package delivery_test

import (
	"testing"

	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/playback"
)

// The Maker's playlist is in the form Overfin's rewriter takes.
func TestPlaylistRewritten(t *testing.T) {
	for _, ext := range []string{".ts", ".mp4"} {
		if _, err := playback.RewriteVariant(delivery.Playlist([]float64{0, 6}, 9, ext)); err != nil {
			t.Errorf("%s: %v", ext, err)
		}
	}
}
