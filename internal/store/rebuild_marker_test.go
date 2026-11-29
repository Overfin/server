package store

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var (
	sqlComment   = regexp.MustCompile(`--[^\n]*`)
	referencesTo = regexp.MustCompile(`(?i)\bREFERENCES\s+"?(\w+)"?`)
	droppedTable = regexp.MustCompile(`(?i)\bDROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?"?(\w+)"?`)
	renamedTable = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+"?(\w+)"?\s+RENAME\s+TO\b`)
)

// Every migration that drops or renames a table another table points at
// runs with foreign keys off: with them on, dropping it deletes (or
// unlinks) every row pointing at it, silently, and renaming it moves the
// references onto the old copy about to be dropped. A rebuild of profiles
// without the marker would empty every profile's history.
func TestRebuildsOfReferencedTablesTurnForeignKeysOff(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{}
	referenced := map[string]bool{}
	for _, name := range names {
		body, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		bodies[name] = string(body)
		for _, m := range referencesTo.FindAllStringSubmatch(sqlComment.ReplaceAllString(string(body), ""), -1) {
			referenced[strings.ToLower(m[1])] = true
		}
	}
	for _, name := range names {
		body := bodies[name]
		if foreignKeysAreOff(body) {
			continue
		}
		code := sqlComment.ReplaceAllString(body, "")
		for _, re := range []*regexp.Regexp{droppedTable, renamedTable} {
			for _, m := range re.FindAllStringSubmatch(code, -1) {
				if referenced[strings.ToLower(m[1])] {
					t.Errorf("%s drops or renames %s, which other tables reference, without %q on its first line",
						name, m[1], strings.TrimSpace(foreignKeysOff))
				}
			}
		}
	}
}

// The test above finds what it's for.
func TestRebuildCheckFindsAnUnmarkedRebuild(t *testing.T) {
	body := "CREATE TABLE profiles_new (id TEXT);\nDROP TABLE profiles;\nALTER TABLE profiles_new RENAME TO profiles;"
	if foreignKeysAreOff(body) || !droppedTable.MatchString(body) || droppedTable.FindStringSubmatch(body)[1] != "profiles" {
		t.Error("an unmarked rebuild of profiles isn't seen")
	}
	if m := renamedTable.FindStringSubmatch("ALTER TABLE \"peers\" RENAME TO peers_old;"); m == nil || m[1] != "peers" {
		t.Errorf("a rename isn't seen: %v", m)
	}
	if m := referencesTo.FindStringSubmatch("profile_id TEXT REFERENCES profiles(id) ON DELETE CASCADE"); m == nil || m[1] != "profiles" {
		t.Errorf("a reference isn't seen: %v", m)
	}
}

// The marker is found whatever the file's line endings or byte-order mark,
// and only on the first line (blank lines before it aside).
func TestForeignKeysOffMarker(t *testing.T) {
	for body, want := range map[string]bool{
		"-- overfin: foreign keys off\nDROP TABLE x;":          true,
		"-- overfin: foreign keys off\r\nDROP TABLE x;":        true,
		"\ufeff-- overfin: foreign keys off\nDROP TABLE x;":    true,
		"-- overfin: foreign keys off":                         true,
		"-- overfin: foreign keys off \nDROP TABLE x;":         true,
		"\n-- overfin: foreign keys off\nDROP TABLE x;":        true,
		"-- other\n-- overfin: foreign keys off\nDROP TABLE x": false,
		"DROP TABLE x;": false,
	} {
		if got := foreignKeysAreOff(body); got != want {
			t.Errorf("%q: %v, want %v", body, got, want)
		}
	}
}
