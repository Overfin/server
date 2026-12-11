// Package media holds a version's file and the subtitle files beside it,
// as Overfin's index has them, a stream as Overfin reads it, and the
// check of an item's ID.
package media

import (
	"errors"
	"regexp"
	"strings"
)

// Stream is an audio or subtitle stream of a version: one of its file's
// (as ffprobe reads it), or a subtitle file beside it.
type Stream struct {
	// Index is ffprobe's stream index in the file; a subtitle file's
	// is past any of the file's (10 000, then on).
	Index int
	// Kind is "audio" or "subtitle".
	Kind     string
	Codec    string
	Language string
	// Title is the track's own, as the file names it ("VFQ",
	// "Commentary").
	Title    string
	Channels int
	// Default, Forced and HearingImpaired are its flags; Text, a
	// subtitle of text, not pictures.
	Default, Forced, HearingImpaired, Text bool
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
	// Container is its file's extension ("mkv", "mp4").
	Container string
	// Subtitles are the subtitle files beside it.
	Subtitles []Stream
	// Parts are a stacked film's files (CD1, CD2): its first is Path; 1
	// for one file. PartPaths are their paths in order, when more than
	// one; like Path, never logged or kept.
	Parts     int
	PartPaths []string
	// SubtitleFiles are the paths of the subtitle files beside it, by
	// their index in Subtitles. Like Path, never logged or kept.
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
