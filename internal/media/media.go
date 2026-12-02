// Package media holds the records Overfin's index and site speak in:
// items in the shape the site's API has always had (Jellyfin's), a
// version's file and its streams.
package media

import (
	"errors"
	"regexp"
	"strings"
)

// RawItem is an item as Overfin's index and site speak of it (the shape
// of Jellyfin's item objects, which the site's API kept).
type RawItem struct {
	Id                string
	Name              string
	SortName          string
	ParentId          string
	Type              string
	CollectionType    string
	PremiereDate      string
	DateCreated       string
	ProductionYear    int
	RunTimeTicks      int64
	OfficialRating    string
	CommunityRating   *float64
	Overview          string
	Tags              []string
	Chapters          []Chapter
	ProviderIds       map[string]string
	ImageTags         map[string]string
	BackdropImageTags []string
	UserData          *UserData
	SeriesId          string
	SeriesName        string
	SeasonId          string
	ParentIndexNumber *int
	IndexNumber       *int
	IndexNumberEnd    *int
	Status            string
	// No Path: where files are never leaves Overfin (SECURITY.md rule
	// 78).
	ChildCount *int
	// PartCount is a video's files when it is several played one after
	// the other (stacked files: "cd1", "cd2"); absent for one.
	PartCount *int
	// MediaStreams are a file's streams; only the catalog asks for them,
	// for its audio's languages.
	MediaStreams []MediaStream
}

// Chapter is a chapter of an item's file.
type Chapter struct {
	StartPositionTicks int64
	Name               string
	ImageTag           string
}

type UserData struct {
	PlaybackPositionTicks int64
	PlayCount             int
	IsFavorite            bool
	Played                bool
	LastPlayedDate        string
	UnplayedItemCount     *int
}

// ItemPage is one page of items.
type ItemPage struct {
	Items            []RawItem
	TotalRecordCount int
	// NoCount is set when the total wasn't asked for, so TotalRecordCount
	// means nothing.
	NoCount bool `json:"-"`
}

// ItemQuery is a validated item listing. Values are already checked by the
// caller; here they only become query parameters.
type ItemQuery struct {
	ParentID   string
	Recursive  bool
	Types      []string // item types: Movie, Series, Episode…
	MinDate    string   // YYYY-MM-DD
	MaxDate    string
	IsPlayed   *bool
	IsFavorite *bool
	Resumable  bool
	SortBy     string
	Descending bool
	StartIndex int
	Limit      int
	// ExtraFields asks for more fields than listings need, such as
	// "ProviderIds".
	ExtraFields string
	// IDs, when set, asks for these items only (validated by the caller).
	IDs []string
}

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
