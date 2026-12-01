package catalog

import "time"

// Status says where the index stands, for the control panel (package
// index builds the index).
type Status struct {
	Titles map[string]int `json:"titles"`
	// Unmatched counts, by kind, the titles that can't be matched to TMDB
	// (store.CatalogUnmatched).
	Unmatched map[string]int `json:"unmatched"`
	FullAt    time.Time      `json:"fullAt"`
	ChangesAt time.Time      `json:"changesAt"`
	// Error is the last read's failure, if it failed.
	Error string `json:"error,omitempty"`
}
