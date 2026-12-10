// Package sourcecheck holds repository-wide checks on the source itself.
package sourcecheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// invisible are characters that can make source code read differently from
// what it does ("Trojan Source"): direction overrides and isolates, and byte
// order marks inside a file. Escape them ("\u202E") instead.
func invisible(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069,
		r == 0x200E, r == 0x200F, r == 0x061C, r == 0xFEFF:
		return true
	}
	return false
}

// hidden says whether a folder under root is hidden (.git, an editor's or
// an agent's, with copies of the repository inside): not walked.
func hidden(root, path string, d fs.DirEntry) bool {
	return path != root && strings.HasPrefix(d.Name(), ".")
}

// checkedText are the kinds of text file checked: the code, the site's
// with it, scripts, templates and configuration.
var checkedText = map[string]bool{".go": true, ".sql": true, ".md": true, ".yaml": true, ".yml": true, ".toml": true,
	".js": true, ".ts": true, ".svelte": true, ".html": true, ".css": true, ".json": true, ".sh": true, ".txt": true,
	".service": true, ".svg": true, ".example": true}

func TestNoInvisibleCharactersInSource(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Vendored third-party files are checked against their published
		// hashes instead.
		// .github's workflows are source too.
		if d.IsDir() && (hidden(root, path, d) && d.Name() != ".github" || d.Name() == "node_modules" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		if d.IsDir() || !checkedText[filepath.Ext(path)] {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, r := range line {
				if invisible(r) {
					t.Errorf("%s:%d: invisible character U+%04X", path, i+1, r)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The core is the gateway: it serves whatever site a build gives it, and
// never bundles a client itself. Only builds (cmd/…) import overfin-web.
func TestCoreDoesNotBundleTheWebClient(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() && (hidden(root, path, d) || rel == "cmd" || rel == "examples") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), `"github.com/overfin/web"`) {
			t.Errorf("%s imports overfin-web; only builds (cmd/…) may", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
