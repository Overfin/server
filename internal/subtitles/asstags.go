package subtitles

import (
	"regexp"
	"strconv"
	"strings"
)

// assToWebVTT turns a subtitle's ASS override tags ({\i1}, {\an8}, \N…)
// into what WebVTT says the same way, as MSFP's WebVTT keeps it (MSFP
// Media video 6.3): italic and bold (<i>, <b>), a colour (WebVTT's eight,
// the nearest), new lines, and where the cue sits (line, align), as the
// cue's text and settings (" line:0 align:left", or ""). What WebVTT
// can't say (fonts, sizes, \pos, karaoke, animations) goes; drawings
// (shapes between \p1 and \p0) go with their text. They're found in ASS
// and SSA tracks, and often in SRT files too.
//
// raw: ASS's or SSA's text field, whose characters are all text (escaped
// here); otherwise SRT's or WebVTT's text, whose <i> and <b> stay,
// <font color> becomes a colour and <u> goes.
func assToWebVTT(text string, raw bool) (string, string) {
	s := &assState{lines: []*strings.Builder{{}}}
	at := 0
	for _, m := range assBlock.FindAllStringSubmatchIndex(text, -1) {
		s.plain(text[at:m[0]], raw)
		s.override(text[m[2]:m[3]])
		at = m[1]
	}
	s.plain(text[at:], raw)
	lines := make([]string, len(s.lines))
	for i, l := range s.lines {
		lines[i] = l.String()
	}
	return strings.Join(lines, "\n"), cueSettings(s.align)
}

var (
	assBlock        = regexp.MustCompile(`\{([^}]*)\}`)
	assAnimation    = regexp.MustCompile(`\\t\([^)]*\)`)
	assAlignment    = regexp.MustCompile(`^an([1-9])$`)
	assLegacy       = regexp.MustCompile(`^a(\d{1,2})$`)
	assItalic       = regexp.MustCompile(`^i([01]?)$`)
	assBold         = regexp.MustCompile(`^b(\d*)$`)
	assColour       = regexp.MustCompile(`^1?c(?:&H([0-9A-Fa-f]{1,8})&?)?$`)
	assDrawing      = regexp.MustCompile(`^p(\d+)$`)
	htmlUnderline   = regexp.MustCompile(`(?i)</?u>`)
	htmlFont        = regexp.MustCompile(`(?i)<font\b([^>]*)>`)
	htmlFontColour  = regexp.MustCompile(`(?i)color\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)
	htmlFontEnd     = regexp.MustCompile(`(?i)</font>`)
	rawTextEscaping = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	assSpecials     = strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, " ")
)

// cueSettings say where a cue sits, from ASS's numpad alignment (1 bottom
// left … 9 top right; 2, bottom centre, is WebVTT's default).
func cueSettings(align int) string {
	var parts []string
	switch align {
	case 7, 8, 9:
		parts = append(parts, "line:0")
	case 4, 5, 6:
		parts = append(parts, "line:50%,center")
	}
	switch align {
	case 1, 4, 7:
		parts = append(parts, "align:left")
	case 3, 6, 9:
		parts = append(parts, "align:right")
	}
	if len(parts) == 0 {
		return ""
	}
	return " " + strings.Join(parts, " ")
}

// webVTTColours are WebVTT's colours.
var webVTTColours = []struct {
	name    string
	r, g, b int
}{
	{"white", 255, 255, 255}, {"lime", 0, 255, 0}, {"cyan", 0, 255, 255}, {"red", 255, 0, 0},
	{"yellow", 255, 255, 0}, {"magenta", 255, 0, 255}, {"blue", 0, 0, 255}, {"black", 0, 0, 0},
}

// nearestColour is the nearest of WebVTT's colours; white, the usual one,
// is no colour at all ("").
func nearestColour(r, g, b int) string {
	best, bestDistance := "", -1
	for _, c := range webVTTColours {
		d := (c.r-r)*(c.r-r) + (c.g-g)*(c.g-g) + (c.b-b)*(c.b-b)
		if bestDistance < 0 || d < bestDistance {
			best, bestDistance = c.name, d
		}
	}
	if best == "white" {
		return ""
	}
	return best
}

// assColourOf is an ASS colour: &HBBGGRR& (blue first), with alpha before
// it or not.
func assColourOf(hex string) string {
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return ""
	}
	return nearestColour(int(v&0xFF), int(v>>8&0xFF), int(v>>16&0xFF))
}

// htmlColourOf is an HTML colour (SRT's <font color>): #rrggbb, #rgb, or
// a few names.
func htmlColourOf(value string) string {
	v := strings.ToLower(strings.Trim(strings.TrimSpace(value), `"'`))
	if hex, ok := strings.CutPrefix(v, "#"); ok {
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		rgb, err := strconv.ParseUint(hex, 16, 32)
		if len(hex) != 6 || err != nil {
			return ""
		}
		return nearestColour(int(rgb>>16&0xFF), int(rgb>>8&0xFF), int(rgb&0xFF))
	}
	switch v {
	case "green", "lime":
		return "lime"
	case "aqua", "cyan":
		return "cyan"
	case "red", "yellow", "black":
		return v
	case "fuchsia", "magenta":
		return "magenta"
	case "blue", "navy":
		return "blue"
	}
	return ""
}

// assState is a subtitle's text as it's turned: its lines so far, and
// the style the last tags left.
type assState struct {
	lines        []*strings.Builder
	italic, bold bool
	colour       string
	drawing      bool
	// align is the first alignment (as in ASS); 0 for none.
	align int
}

// plain adds text between overrides, in the style they left.
func (s *assState) plain(text string, raw bool) {
	if s.drawing || text == "" {
		return
	}
	text = assSpecials.Replace(text)
	if raw {
		text = rawTextEscaping.Replace(text)
	} else {
		text = htmlUnderline.ReplaceAllString(text, "")
		text = htmlFontEnd.ReplaceAllString(text, "</c>")
		// Every <font> opens a colour, white when it names none, so its
		// </font> closes one.
		text = htmlFont.ReplaceAllStringFunc(text, func(tag string) string {
			if c := htmlFontColour.FindStringSubmatch(tag); c != nil {
				if name := htmlColourOf(c[1]); name != "" {
					return "<c." + name + ">"
				}
			}
			return "<c.white>"
		})
	}
	for i, piece := range strings.Split(text, "\n") {
		if i > 0 {
			s.lines = append(s.lines, &strings.Builder{})
		}
		if piece != "" {
			s.run(s.lines[len(s.lines)-1], piece)
		}
	}
}

// run writes a run of text in the style it has, its tags closed at its
// end (so every line is balanced).
func (s *assState) run(line *strings.Builder, text string) {
	if s.colour != "" {
		line.WriteString("<c." + s.colour + ">")
	}
	if s.bold {
		line.WriteString("<b>")
	}
	if s.italic {
		line.WriteString("<i>")
	}
	line.WriteString(text)
	if s.italic {
		line.WriteString("</i>")
	}
	if s.bold {
		line.WriteString("</b>")
	}
	if s.colour != "" {
		line.WriteString("</c>")
	}
}

// legacyAlignment is SSA's \a as ASS's numpad: 1-3 bottom, 5-7 top, 9-11
// middle (left, centre, right).
var legacyAlignment = map[int]int{1: 1, 2: 2, 3: 3, 5: 7, 6: 8, 7: 9, 9: 4, 10: 5, 11: 6}

// override follows an override block's tags, in order.
func (s *assState) override(block string) {
	// Animations (\t(…)) hold tags for later: not followed.
	block = assAnimation.ReplaceAllString(block, "")
	for _, tag := range strings.Split(block, `\`) {
		t := strings.TrimSpace(tag)
		if t == "" {
			continue
		}
		var m []string
		switch {
		// A new line or a hard space written in braces ({\N}): text all the same.
		case t == "N" || t == "n" || t == "h":
			s.plain(`\`+t, false)
		case s.match(assAlignment, t, &m):
			if s.align == 0 {
				s.align, _ = strconv.Atoi(m[1])
			}
		case s.match(assLegacy, t, &m):
			if s.align == 0 {
				n, _ := strconv.Atoi(m[1])
				s.align = legacyAlignment[n]
			}
		case s.match(assItalic, t, &m):
			s.italic = m[1] == "1"
		case s.match(assBold, t, &m):
			s.bold = m[1] != "" && m[1] != "0"
		case s.match(assColour, t, &m):
			s.colour = ""
			if m[1] != "" {
				s.colour = assColourOf(m[1])
			}
		case strings.HasPrefix(t, "r"):
			s.italic, s.bold, s.colour = false, false, ""
		case s.match(assDrawing, t, &m):
			s.drawing = strings.TrimLeft(m[1], "0") != ""
		}
	}
}

// match says whether re matches t, its groups in m.
func (s *assState) match(re *regexp.Regexp, t string, m *[]string) bool {
	*m = re.FindStringSubmatch(t)
	return *m != nil
}
