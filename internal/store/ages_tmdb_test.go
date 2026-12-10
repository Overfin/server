package store

import (
	"testing"

	"github.com/overfin/server/internal/tmdb"
)

// Every certification the age tables know passes the TMDB client's check.
func TestAgesKeysPassTMDBCheck(t *testing.T) {
	for name, table := range map[string]map[string]map[string]int{"film": filmAges, "tv": tvAges} {
		for cc, levels := range table {
			for cert := range levels {
				r := tmdb.Ratings{}
				r.Add(cc, cert)
				if len(r[cc]) != 1 || r[cc][0] != cert {
					t.Errorf("%s %s %q dropped/changed by tmdb check: %v", name, cc, cert, r[cc])
				}
			}
		}
	}
}

// A Korean adult film rated KR "Restricted Screening" and JP "R15+", KR the
// ratings country: the KR rating was dropped by the TMDB check (over 16
// bytes), and the age fell to the other country's 15 (rule 41).
func TestKRRestrictedScreeningAge(t *testing.T) {
	r := tmdb.Ratings{}
	r.Add("KR", "Restricted Screening")
	r.Add("JP", "R15+")
	age, ok := TitleAge("movie", r, "KR")
	if !ok || age != 19 {
		t.Errorf("age %d %v, want 19 (KR Restricted Screening)", age, ok)
	}
}
