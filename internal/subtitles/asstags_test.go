package subtitles

import "testing"

func TestASSTags(t *testing.T) {
	for _, c := range []struct {
		in        string
		raw       bool
		text, set string
	}{
		// New lines and spaces.
		{`Hello\Nworld\hhere`, true, "Hello\nworld here", ""},
		{`a\nb`, true, "a\nb", ""},
		{`one{\N}two`, false, "one\ntwo", ""},
		// Styles.
		{`{\i1}Hello{\i0} world`, true, "<i>Hello</i> world", ""},
		{`{\b1}Loud`, true, "<b>Loud</b>", ""},
		{`{\b700}Heavy`, true, "<b>Heavy</b>", ""},
		{`{\c&H00FFFF&\i1}both{\r} plain`, true, "<c.yellow><i>both</i></c> plain", ""},
		{`{\i1}one\Ntwo`, true, "<i>one</i>\n<i>two</i>", ""},
		{`{\c&HFFFFFF&}text`, true, "text", ""},
		{`{\1c&H0000FF&}red`, true, "<c.red>red</c>", ""},
		{`{\fs40\fnArial\pos(10,10)\blur2\t(\fs20)}Sized`, true, "Sized", ""},
		// Placement.
		{`{\an8}Top`, true, "Top", " line:0"},
		{`{\an7}Top left`, true, "Top left", " line:0 align:left"},
		{`{\an5}Middle`, true, "Middle", " line:50%,center"},
		{`{\an3}Right`, true, "Right", " align:right"},
		{`{\an2}Bottom`, true, "Bottom", ""},
		{`{\an8}x{\an2}`, true, "x", " line:0"},
		{`{\a6}old`, true, "old", " line:0"},
		{`{\an8}srt`, false, "srt", " line:0"},
		// Drawings.
		{`{\pos(10,10)\p1}m 0 0 l 100 0 100 100 0 100{\p0}Sign`, true, "Sign", ""},
		{`{\an7\p2}m 0 0 l 10 0 10 10`, true, "", " line:0 align:left"},
		{`{\pbo2}Box text`, true, "Box text", ""},
		// Raw text escaped.
		{"a <b> & c", true, "a &lt;b&gt; &amp; c", ""},
		// SRT's tags.
		{"<i>kept</i> <b>too</b>", false, "<i>kept</i> <b>too</b>", ""},
		{`<font color="#ff0000">red</font>`, false, "<c.red>red</c>", ""},
		{"<font color=green>green</font>", false, "<c.lime>green</c>", ""},
		{`<font face="Arial">face</font>`, false, "<c.white>face</c>", ""},
		{"<u>under</u>", false, "under", ""},
	} {
		text, set := assToWebVTT(c.in, c.raw)
		if text != c.text || set != c.set {
			t.Errorf("%q: %q %q, want %q %q", c.in, text, set, c.text, c.set)
		}
	}
}

func TestASSInWebVTT(t *testing.T) {
	got := string(webVTT("S_TEXT/ASS", []Block{{Start: 2, Duration: 1, Data: []byte(`3,0,Default,,0,0,0,,{\an8\i1}Top\Nline`)}}))
	if want := "WEBVTT\n\n00:00:02.000 --> 00:00:03.000 line:0\n<i>Top</i>\n<i>line</i>\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if assField("3,0,Default,,0,0,0,,a, b") != "a, b" || assField("no fields") != "no fields" {
		t.Error("assField")
	}
}

// A cue's text never holds the timing arrow, however written; its end is
// its duration's, or 5 s on (the next line's start if sooner and later)
// when it has none or one no line lasts.
func TestWebVTTCueArrowAndEnds(t *testing.T) {
	got := string(webVTT("S_TEXT/UTF8", []Block{
		{Start: 1, Duration: 1, Data: []byte("00:00:01.000 ---> 00:00:02.000")},
		{Start: 5, Duration: 1e16, Data: []byte("huge")},
		{Start: 20, Data: []byte("same start")},
		{Start: 20, Data: []byte("next")},
		{Start: 30, Data: []byte("earlier next")},
		{Start: 28, Duration: 1, Data: []byte("last")},
	}))
	want := "WEBVTT\n\n" +
		"00:00:01.000 --> 00:00:02.000\n00:00:01.000 -> 00:00:02.000\n\n" +
		"00:00:05.000 --> 00:00:10.000\nhuge\n\n" +
		"00:00:20.000 --> 00:00:25.000\nsame start\n\n" +
		"00:00:20.000 --> 00:00:25.000\nnext\n\n" +
		"00:00:30.000 --> 00:00:35.000\nearlier next\n\n" +
		"00:00:28.000 --> 00:00:29.000\nlast\n"
	if got != want {
		t.Errorf("%q\nwant %q", got, want)
	}
}
