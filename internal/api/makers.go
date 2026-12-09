package api

import "github.com/overfin/server/internal/store"

// makers adds a film's or a series' facts from TMDB to its page: its
// original name and language, dates, studios, networks, countries, a
// series' state and size, its IMDb ID and its trailer's link.
func makers(out *titleDetail, d store.TitleDetails) {
	out.OriginalName, out.OriginalLanguage = d.OriginalName, d.Language
	out.ReleaseDate, out.LastAirDate = d.ReleaseDate, d.LastAirDate
	out.Studios, out.Networks, out.Countries = d.Studios, d.Networks, d.Countries
	out.Status, out.SeasonTotal, out.EpisodeTotal = d.Status, d.SeasonCount, d.EpisodeCount
	out.IMDb, out.Trailer = d.IMDb, d.Trailer
}
