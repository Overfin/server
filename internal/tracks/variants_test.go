package tracks

import (
	"testing"

	"github.com/overfin/server/internal/media"
)

// Common release wordings for a variant: "French (Canada)" (the form
// many tools and stores write) and "Latin American Spanish". Each should
// read as its variant, and not merge with the plain language's track.
func TestVariantWordings(t *testing.T) {
	for _, c := range []struct{ language, title, want string }{
		{"fre", "French (Canada)", "fr-CA"},
		{"fre", "Français (Canada)", "fr-CA"},
		{"spa", "Latin American Spanish", "es-419"},
		{"spa", "Spanish (Latin American)", "es-419"},
		{"por", "Português (Brasileiro)", "pt-BR"},
	} {
		if got := Audio(media.Stream{Kind: "audio", Language: c.language, Title: c.title}).Language; got != c.want {
			t.Errorf("%s %q: %q, want %q", c.language, c.title, got, c.want)
		}
	}
	// The Quebec dub, 2.0, beside a plain French 5.1: both stay.
	audio, _, _ := Read([]media.Stream{
		{Index: 1, Kind: "audio", Language: "fre", Title: "French (Canada)", Channels: 2},
		{Index: 2, Kind: "audio", Language: "fre", Channels: 6},
	})
	if len(audio) != 2 {
		t.Errorf("the Quebec dub merged away: %+v", audio)
	}
}
