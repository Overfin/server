package library

// Titles, whether a library has them or not (milestone 5), as the API
// shows them.

// TitleParent is the series a season or an episode is of.
type TitleParent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// EpisodeCount is how much of a series or a season the library has.
type EpisodeCount struct {
	InLibrary int `json:"inLibrary"`
	Aired     int `json:"aired"`
}

// Rating is a title's users' score at one source.
type Rating struct {
	// Source is where it comes from: "tmdb".
	Source string `json:"source"`
	// Value is out of 10, to one decimal; Votes, how many people's.
	Value float64 `json:"value"`
	Votes int     `json:"votes"`
}

// TitleSummary is a title wherever it's listed.
type TitleSummary struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // movie, series, season, episode, other
	Name string `json:"name"`
	Year int    `json:"year,omitempty"`
	// AirDate is a season's or an episode's, YYYY-MM-DD.
	AirDate string `json:"airDate,omitempty"`
	// DurationMs is how long it is: its file's real length when the
	// libraries have it (FromFile), else TMDB's runtime.
	DurationMs int64 `json:"durationMs,omitempty"`
	FromFile   bool  `json:"-"`
	// Certification is its rating in the server's ratings country (its
	// series', for a season or an episode).
	Certification string `json:"certification,omitempty"`
	// Age is its age as Overfin works it out from its ratings in any
	// country (its series', for a season or an episode); nil when unknown.
	Age *int `json:"age,omitempty"`
	// Ratings are its users' scores, by source (TMDB's, for now): a film's
	// or a series'.
	Ratings []Rating `json:"ratings,omitempty"`
	// Availability: available, partiallyAvailable (a series or a season
	// with some of its episodes) or missing.
	Availability string       `json:"availability"`
	Playable     bool         `json:"playable"`
	Series       *TitleParent `json:"series,omitempty"`
	// Season is an episode's.
	Season        *TitleParent  `json:"season,omitempty"`
	SeasonNumber  *int          `json:"seasonNumber,omitempty"`
	EpisodeNumber *int          `json:"episodeNumber,omitempty"`
	EpisodeCount  *EpisodeCount `json:"episodeCount,omitempty"`
	Images        *Images       `json:"images,omitempty"`
	UserState     *UserState    `json:"userState,omitempty"`
	// Request is the account's latest request covering it, if any.
	Request *TitleRequest `json:"request,omitempty"`
	// Upcoming marks a title no library has that isn't out yet as the
	// server shows titles: listed (a collection's films), but it has no page
	// and can't be requested until it's out.
	Upcoming bool `json:"upcoming,omitempty"`
	// LeavesAt is when it leaves the server (RFC 3339), for the profile
	// that keeps it for later or is partway through it: held for a last
	// watch. A series carries its first season to leave.
	LeavesAt string `json:"leavesAt,omitempty"`
}

// TitleRequest is a request covering a title: its ID and status.
type TitleRequest struct {
	// ID is the request's when the account made it (it may cancel it);
	// absent for someone else's.
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
}

// TitlePrefix starts every title's ID.
const TitlePrefix = "title_"

// CollectionPrefix starts every collection's ID.
const CollectionPrefix = "collection_"

// Collection is one of TMDB's collections (a series of films, such as a
// saga) a library has films of: in a list, its films aren't given.
type Collection struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Overview string  `json:"overview,omitempty"`
	Images   *Images `json:"images,omitempty"`
	// InLibrary is how many of its films the profile has in a library, of
	// Films it sees on its page.
	InLibrary int `json:"inLibrary"`
	Films     int `json:"films"`
	// Items are its films, in release order, as the profile may see them
	// (those not out yet marked upcoming); only on its own page.
	Items []TitleSummary `json:"items,omitempty"`
}
