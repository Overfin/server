package delivery_test

import (
	"strings"
	"testing"

	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/playback"
)

// The own Maker's playlist is in the form Overfin's rewriter takes (as
// Jellyfin's).
func TestPlaylistRewritten(t *testing.T) {
	for _, ext := range []string{".ts", ".mp4"} {
		up := playback.Upstream{Path: "/Videos/" + strings.Repeat("a", 32) + "/main.m3u8"}
		if _, err := playback.RewriteVariant(delivery.Playlist([]float64{0, 6}, 9, ext), up); err != nil {
			t.Errorf("%s: %v", ext, err)
		}
	}
}
