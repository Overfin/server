package jellyfin

import ()

// MediaStream is one stream of an item's file as Jellyfin lists it (the
// catalog's languages and frames, before Overfin read the file itself).
type MediaStream struct {
	Index    int
	Type     string
	Codec    string
	Language string
	// Title is the track's own, as the file names it ("VFQ", "Commentary");
	// DisplayTitle, Jellyfin's, made of its language and format.
	Title                string
	DisplayTitle         string
	Channels             int
	IsDefault            bool
	IsForced             bool
	IsHearingImpaired    bool
	IsTextSubtitleStream bool
	// IsExternal: a subtitle file beside the video, not one of its streams.
	IsExternal bool
	Width      int
	Height     int
	VideoRange string
	// For the player's information: SDR, HDR10, HDR10Plus, DOVIWithHDR10…
	VideoRangeType string
	Profile        string
	BitDepth       int
	BitRate        int // bits per second
}
