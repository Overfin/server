package emails

import (
	"io/fs"
	"regexp"
	"testing"

	"github.com/overfin/server/internal/theme"
)

// Every color a template names is one of the theme's: one it lacks comes
// out empty ("background:;"), as the pairing code's box did.
func TestTemplatesColorsExist(t *testing.T) {
	named := regexp.MustCompile(`index \.(Light|Dark) "([^"]+)"`)
	light, dark := theme.Colors(true), theme.Colors(false)
	n := 0
	fs.WalkDir(builtin, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(builtin, path)
		for _, m := range named.FindAllStringSubmatch(string(b), -1) {
			n++
			colors := light
			if m[1] == "Dark" {
				colors = dark
			}
			if colors[m[2]] == "" {
				t.Errorf("%s: %s color %q isn't the theme's", path, m[1], m[2])
			}
		}
		return nil
	})
	if n == 0 {
		t.Fatal("no color found in the templates")
	}
}
