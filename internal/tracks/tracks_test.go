package tracks

import (
	"testing"

	"github.com/overfin/server/internal/media"
)

func names(ts []Track) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

func indexes(ts []Track) []int {
	var out []int
	for _, t := range ts {
		out = append(out, t.Index)
	}
	return out
}

func same[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Predator: Badlands' tracks, as its file has them: one audio entry per
// language, the most channels; French subtitles from the text track, not
// the pictures; English, the pictures (none in text), for the hard of
// hearing since there's nothing else; the forced French, apart, from text.
func TestPredator(t *testing.T) {
	audio, subs, forced := Read([]media.Stream{
		{Index: 1, Kind: "audio", Language: "fre", Title: "FR VFQ : DD+ 5.1", Channels: 6, Default: true},
		{Index: 2, Kind: "audio", Language: "eng", Title: "ENG : TrueHD Atmos 7.1", Channels: 8},
		{Index: 3, Kind: "subtitle", Language: "fre", Title: "FR Forced : SRT", Forced: true, Text: true},
		{Index: 4, Kind: "subtitle", Language: "fre", Title: "FR Full : SRT", Text: true},
		{Index: 5, Kind: "subtitle", Language: "fre", Title: "FR Forced : PGS", Forced: true, Codec: "PGSSUB"},
		{Index: 6, Kind: "subtitle", Language: "fre", Title: "FR Full : PGS", Codec: "PGSSUB"},
		{Index: 7, Kind: "subtitle", Language: "eng", Title: "ENG Full SDH : PGS", Codec: "PGSSUB"},
	})
	if !same(names(audio), []string{"Français (Canada)", "English"}) || audio[0].Language != "fr-CA" || audio[1].Channels != 8 {
		t.Errorf("audio: %+v", audio)
	}
	if !same(indexes(subs), []int{4, 7}) || !subs[0].Text || subs[1].Text || !subs[1].HearingImpaired {
		t.Errorf("subtitles: %+v", subs)
	}
	if !same(indexes(forced), []int{3}) {
		t.Errorf("forced: %+v", forced)
	}
}

// Two French dubs and an English one: each its own entry, named by the
// marker in its title; the 5.1 kept over the stereo of the same variant;
// a commentary and an audio description apart, never merged with the
// film's sound.
func TestAudio(t *testing.T) {
	audio, _, _ := Read([]media.Stream{
		{Index: 1, Kind: "audio", Language: "fre", Title: "[VFQ] Stéréo", Channels: 2},
		{Index: 2, Kind: "audio", Language: "fre", Title: "VFQ 5.1", Channels: 6},
		{Index: 3, Kind: "audio", Language: "fre", Title: "VFF 5.1", Channels: 6},
		{Index: 4, Kind: "audio", Language: "eng", Channels: 6},
		{Index: 5, Kind: "audio", Language: "eng", Title: "Director's Commentary", Channels: 2},
		{Index: 6, Kind: "audio", Language: "fre", Title: "Audiodescription (VFQ)", Channels: 2},
		{Index: 7, Kind: "audio", Language: "spa", Title: "Latino", Channels: 6},
		{Index: 8, Kind: "audio", Language: "spa", Title: "Castellano", Channels: 6},
		{Index: 9, Kind: "audio", Language: "und", Channels: 2},
		// Its tag says France, its title Quebec: the tag wins; 7.1 over 5.1.
		{Index: 10, Kind: "audio", Language: "fr-FR", Title: "VFQ", Channels: 8},
	})
	if !same(indexes(audio), []int{2, 10, 4, 5, 6, 7, 8, 9}) {
		t.Fatalf("kept: %v %v", indexes(audio), names(audio))
	}
	want := []struct{ name, language, role string }{
		{"Français (Canada)", "fr-CA", Main}, {"Français (France)", "fr-FR", Main}, {"English", "en", Main},
		{"English", "en", Commentary}, {"Français (Canada)", "fr-CA", Description}, {"Español (Latinoamérica)", "es-419", Main},
		{"Español (España)", "es-ES", Main}, {"?", "", Main},
	}
	for i, w := range want {
		if a := audio[i]; a.Name != w.name || a.Language != w.language || a.Role != w.role {
			t.Errorf("%d: %+v, want %+v", i, a, w)
		}
	}
}

// Markers are whole words only, and only for their own language.
func TestMarkers(t *testing.T) {
	for _, c := range []struct{ language, title, want string }{
		{"fr", "Français [VFQ]", "fr-CA"}, {"fr", "VFQuality", ""}, {"en", "VFQ", ""}, {"pt", "Português (Brasil)", "pt-BR"},
		{"fr", "", ""}, {"fr-CA", "VFF", ""},
	} {
		if got := region(c.language, c.title); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.language, c.title, got, c.want)
		}
	}
}

// Subtitles: text before pictures, whole before for the hard of hearing;
// DVD pictures left out (Overfin can't show them).
func TestSubtitles(t *testing.T) {
	_, subs, forced := Read([]media.Stream{
		{Index: 1, Kind: "subtitle", Language: "eng", Title: "SDH", Text: true},
		{Index: 2, Kind: "subtitle", Language: "eng", Text: true},
		{Index: 3, Kind: "subtitle", Language: "ger", Codec: "dvdsub"},
		{Index: 4, Kind: "subtitle", Language: "fre", Codec: "pgssub"},
		{Index: 5, Kind: "subtitle", Language: "fre", Title: "Forcés", Codec: "pgssub"},
	})
	if !same(indexes(subs), []int{2, 4}) || !same(indexes(forced), []int{5}) {
		t.Errorf("subtitles %v, forced %v", indexes(subs), indexes(forced))
	}
}

// Inception's separate "….es-MX.srt", listed with no language and
// "es-MX" as its title. A title that's more than a code says nothing.
func TestLanguageFromTitle(t *testing.T) {
	_, subs, _ := Read([]media.Stream{
		{Index: 0, Kind: "subtitle", Title: "es-MX", Text: true},
		{Index: 5, Kind: "subtitle", Language: "eng", Title: "ENG Full", Text: true},
		{Index: 9, Kind: "subtitle", Title: "FR Full", Text: true},
	})
	langs := map[int]string{}
	for _, s := range subs {
		langs[s.Index] = s.Language
	}
	if langs[0] != "es-MX" || langs[5] != "en" || langs[9] != "" {
		t.Errorf("languages %v", langs)
	}
	if got := Audio(media.Stream{Index: 1, Kind: "audio", Title: "fra"}).Language; got != "fr" {
		t.Errorf("audio titled fra: %q", got)
	}
}

// Words joined by a hyphen count ("English-Forced", "English-SDH"): a
// forced track without its flag, listed first, no longer stands for the
// language's full subtitles.
func TestHyphenatedTitles(t *testing.T) {
	_, subs, forced := Read([]media.Stream{
		{Index: 2, Kind: "subtitle", Text: true, Language: "eng", Title: "English-Forced"},
		{Index: 3, Kind: "subtitle", Text: true, Language: "eng", Title: "English"},
	})
	if len(forced) != 1 || len(subs) != 1 || subs[0].Index != 3 {
		t.Errorf("subtitles %+v, forced %+v", subs, forced)
	}
	if !isSDH("English-SDH") || !mentions("Audio-Description", "audio-description") || mentions("Forcedly", "forced") {
		t.Error("words not found as they are")
	}
}
