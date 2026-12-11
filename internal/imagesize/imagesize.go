// Package imagesize is the widths Overfin serves of each type of TMDB
// image: the backend makes only those, and the gateway's cache keeps an
// image under the width it is (a width asked for, rounded up to one).
package imagesize

// ladders are the widths Overfin serves of each type of TMDB image, from
// the smallest. A poster's are the real pixels the site draws it at on a
// phone (1080, 1179 and 1290 wide), 1080p, 1440p and 4K: a card 302,
// 330, 361, 210, 280, 420; the title page's 594, 648, 710, 400, 534, 800
// (decided 2026-12-03).
var ladders = map[string][]int{
	"poster":   {210, 280, 302, 330, 361, 400, 420, 534, 594, 648, 710, 800},
	"backdrop": {320, 640, 1280, 1920, 3840},
	"logo":     {250, 500, 1000, 2000},
	"still":    {320, 640, 1280},
	"profile":  {200, 400, 800},
}

// named are the widths the size names small, medium and large stand for.
var named = map[string]map[string]int{
	"poster":   {"small": 210, "medium": 400, "large": 800},
	"backdrop": {"small": 640, "medium": 1280, "large": 1920},
	"logo":     {"small": 250, "medium": 500, "large": 1000},
	"still":    {"small": 320, "medium": 640, "large": 1280},
	"profile":  {"small": 200, "medium": 400, "large": 800},
}

// Width is the width Overfin serves of a type of TMDB image for one asked
// for: the next in its ladder, or its largest; false for a type it has
// none of, or a width that isn't one.
func Width(typ string, asked int) (int, bool) {
	ladder, ok := ladders[typ]
	if !ok || asked <= 0 {
		return 0, false
	}
	for _, w := range ladder {
		if w >= asked {
			return w, true
		}
	}
	return ladder[len(ladder)-1], true
}

// NamedWidth is the width a size name (small, medium, large) stands for,
// for a type of TMDB image.
func NamedWidth(typ, size string) (int, bool) {
	w, ok := named[typ][size]
	return w, ok
}

// Largest is the largest width served of a type.
func Largest(typ string) int {
	if l := ladders[typ]; len(l) > 0 {
		return l[len(l)-1]
	}
	return 0
}

// Smallest is the smallest width served of a type: the control panel's
// thumbnails.
func Smallest(typ string) int {
	if l := ladders[typ]; len(l) > 0 {
		return l[0]
	}
	return 0
}

// Ladder is the widths served of a type, from the smallest; nil for a
// type there's none of.
func Ladder(typ string) []int { return ladders[typ] }
