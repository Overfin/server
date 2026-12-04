// Package media holds a version's file and its streams, as Overfin's
// index has them, and the check of an item's ID.
package media

import (
	"errors"
	"regexp"
	"strings"
)

// MediaStream is one stream of a version's file.
type MediaStream struct {
	Index    int
	Type     string
	Codec    string
	Language string
	// Title is the track's own, as the file names it ("VFQ", "Commentary");
	// DisplayTitle, made of its language and format.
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

// MaxImageBytes bounds an image read from TMDB.
const MaxImageBytes = 15 << 20 // 15 MiB

// VideoFile is one version of a film or an episode, as Overfin's index
// has it: where its file is, for reading it, never logged or served
// (rule 78), and the subtitle files beside it.
type VideoFile struct {
	ItemID, SourceID string
	Path             string
	Size             int64
	RunTimeTicks     int64
	// NoVideo: its streams were read and none is a video (a broken file,
	// sound only); false while they haven't been.
	NoVideo bool
	// Container is its file's extension ("mkv", "mp4").
	Container string
	// Streams are the subtitle files beside it (IsExternal).
	Streams []MediaStream
	// Parts are a stacked film's files (CD1, CD2): its first is Path; 1
	// for one file.
	Parts int
	// SubtitleFiles are the paths of the subtitle files beside it, by
	// their stream index in Streams. Like Path, never logged or kept.
	SubtitleFiles map[int]string
}

// ---- IDs --------------------------------------------------------------------

var guidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{12}$`)

// NormalizeID validates an item's ID (a GUID, with or without dashes) and
// returns it as 32 lowercase hex characters. IDs are checked like client
// input (SECURITY.md rule 2).
func NormalizeID(id string) (string, error) {
	if !guidPattern.MatchString(id) {
		return "", errors.New("media: malformed ID")
	}
	return strings.ToLower(strings.ReplaceAll(id, "-", "")), nil
}
