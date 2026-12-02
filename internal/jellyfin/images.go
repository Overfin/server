package jellyfin

import (

)

// MaxImageBytes bounds an image read from Jellyfin.
const MaxImageBytes = 15 << 20 // 15 MiB

// Trickplay is a set of seek-bar previews Jellyfin made for a video, at
// one width: sheets of Columns x Rows thumbnails, one every IntervalMs.
type Trickplay struct {
	Width, Height     int // a thumbnail's
	Columns, Rows     int
	Count, IntervalMs int
}
