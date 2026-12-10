package tracks

import (
	"testing"

	"github.com/overfin/server/internal/media"
)

// A Spanish release's forced track, titled "Forzados" and not flagged, comes
// first: it's taken for the Spanish subtitles and the full track is dropped.
func TestForcedInOtherLanguages(t *testing.T) {
	for _, title := range []string{"Forzados", "Forzado", "Forçadas", "Erzwungen", "Forzati", "Español (Forzados)"} {
		_, subs, forced := Read([]media.Stream{
			{Index: 3, Kind: "subtitle", Text: true, Language: "spa", Title: title},
			{Index: 4, Kind: "subtitle", Text: true, Language: "spa", Title: "Completos"},
		})
		if len(forced) != 1 || len(subs) != 1 || subs[0].Index != 4 {
			t.Errorf("%q: subtitles %+v, forced %+v", title, subs, forced)
		}
	}
}
