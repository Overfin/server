package overfin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/msfp-io/msfp-go"
	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
)

// libraries manages Overfin's libraries for the control panel, kept by
// Overfin (store.MediaLibraries) and read by its walk.
type libraries struct {
	g *gateway
	// stat is os.Stat; tests give their own.
	stat func(string) (fs.FileInfo, error)
}

// List is Overfin's libraries.
func (l libraries) List(ctx context.Context) ([]admin.MediaLibrary, error) {
	libs, err := l.g.sh.db.MediaLibraries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]admin.MediaLibrary, 0, len(libs))
	for _, lib := range libs {
		out = append(out, admin.MediaLibrary{Name: lib.Name, Kind: lib.Kind, Folders: lib.Folders})
	}
	return out, nil
}

// find is Overfin's library named name, or a problem saying there's none.
func (l libraries) find(ctx context.Context, name string) (store.MediaLibrary, error) {
	libs, err := l.g.sh.db.MediaLibraries(ctx)
	if err != nil {
		return store.MediaLibrary{}, err
	}
	i := slices.IndexFunc(libs, func(lib store.MediaLibrary) bool { return lib.Name == name })
	if i < 0 {
		return store.MediaLibrary{}, admin.Problem("There's no library named " + name + ".")
	}
	return libs[i], nil
}

// exist checks that each folder is one, as Overfin sees it, not one of
// Overfin's own (the walk leaves those out: the library would stay empty
// without a word), and no other library's than self's (the walk and the
// events would each give its files to one of them, not the same).
func (l libraries) exist(ctx context.Context, self string, folders []string) error {
	libs, err := l.g.sh.db.MediaLibraries(ctx)
	if err != nil {
		return err
	}
	taken := map[string]string{}
	for _, lib := range libs {
		if lib.ID != self {
			for _, f := range lib.Folders {
				taken[realFolder(f)] = lib.Name
			}
		}
	}
	for _, f := range folders {
		if !filepath.IsAbs(f) {
			return admin.Problem(f + " isn't a full path.")
		}
		stat := l.stat
		if stat == nil {
			stat = os.Stat
		}
		st, err := stat(f)
		if err != nil || !st.IsDir() {
			return admin.Problem(f + " doesn't exist, as Overfin sees it.")
		}
		if files.Owned(f) {
			return admin.Problem(f + " is one of Overfin's own folders, or inside one.")
		}
		if other, ok := taken[realFolder(f)]; ok {
			return admin.Problem(f + " is a folder of the library " + other + " already.")
		}
	}
	return nil
}

// realFolder is a folder with its links resolved (as written, when they
// can't be).
func realFolder(f string) string {
	if real, err := filepath.EvalSymlinks(f); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(f)
}

func (l libraries) Add(ctx context.Context, name, kind string, folders []string) error {
	if _, err := l.find(ctx, name); err == nil {
		return admin.Problem("There's a library named " + name + " already.")
	}
	if err := l.exist(ctx, "", folders); err != nil {
		return err
	}
	if err := l.g.sh.db.PutMediaLibrary(ctx, store.MediaLibrary{ID: newLibraryID(), Name: name, Kind: kind, Folders: folders}); err != nil {
		return err
	}
	l.walk()
	return nil
}

// newLibraryID is a new library's ID: 32 random hex digits, the form
// libraries' IDs have always had.
func newLibraryID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Change renames a library and sets its folders; its ID stays.
func (l libraries) Change(ctx context.Context, name, newName string, folders []string) error {
	lib, err := l.find(ctx, name)
	if err != nil {
		return err
	}
	if newName != "" && newName != name {
		if _, err := l.find(ctx, newName); err == nil {
			return admin.Problem("There's a library named " + newName + " already.")
		}
		lib.Name = newName
	}
	if folders != nil {
		if err := l.exist(ctx, lib.ID, folders); err != nil {
			return err
		}
		lib.Folders = folders
	}
	if err := l.g.sh.db.PutMediaLibrary(ctx, lib); err != nil {
		return err
	}
	if folders != nil {
		l.walk()
	}
	return nil
}

// Remove removes a library. Its offers, to paired servers and to groups,
// go first (SECURITY.md rule 96): withdrawn and not removed fails safe.
func (l libraries) Remove(ctx context.Context, name string) error {
	lib, err := l.find(ctx, name)
	if err != nil {
		return err
	}
	if lib.ID != "" {
		if err := withdrawLibrary(ctx, l.g.sh.fed.current(), lib.ID); err != nil {
			return fmt.Errorf("withdrawing the library from paired servers and groups: %w", err)
		}
	}
	if err := l.g.sh.db.RemoveMediaLibrary(ctx, lib.ID); err != nil && !errors.Is(err, store.ErrNoLibrary) {
		return err
	}
	// Its titles leave the index now, in the background (a large
	// library takes a while).
	if prune := l.g.sh.pruneIndex; prune != nil {
		logger := l.g.sh.logger
		go func() {
			if err := prune(context.WithoutCancel(ctx)); err != nil {
				logger.Warn("index: a removed library's titles couldn't be taken out; tried again at the next start", "err", err)
			}
		}()
	}
	l.walk()
	return nil
}

// withdrawLibrary offers library id to nobody any more, through the
// engine, so peers' next readings leave it out and their playbacks from
// it end: paired servers (LibraryRemoved) and groups (SetGroupOffers,
// for each group it's offered to). Nothing to do with no engine.
func withdrawLibrary(ctx context.Context, eng *msfp.Engine, id string) error {
	if eng == nil {
		return nil
	}
	if err := eng.LibraryRemoved(ctx, id); err != nil {
		return err
	}
	groups, err := eng.Groups(ctx)
	if errors.Is(err, msfp.ErrNoGroups) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, g := range groups {
		if !slices.Contains(g.Offers, id) {
			continue
		}
		keep := slices.DeleteFunc(slices.Clone(g.Offers), func(o string) bool { return o == id })
		if err := eng.SetGroupOffers(ctx, g.ID, keep); err != nil {
			return err
		}
	}
	return nil
}

// Scan has Overfin's walk look at every library's folders now.
func (l libraries) Scan(ctx context.Context) error {
	l.walk()
	return nil
}

// walk has Overfin's walk walk every library now, when it runs.
func (l libraries) walk() {
	if w := l.g.sh.walker; w != nil {
		w.Walk()
	}
}

// Browse lists the folders in dir ("" is the top), as Overfin sees them,
// but its own (files.Owned: its data, secret key, cache; not media), also
// reached through a link; not inside one.
func (l libraries) Browse(ctx context.Context, dir string) ([]string, error) {
	if dir == "" {
		dir = "/"
	}
	if !filepath.IsAbs(dir) {
		return nil, admin.Problem(dir + " isn't a full path.")
	}
	if files.Owned(dir) {
		return nil, admin.Problem(dir + " is one of Overfin's own folders.")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, admin.Problem(dir + " doesn't exist, as Overfin sees it.")
	}
	paths := []string{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if files.Owned(path) {
			continue
		}
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func newLibraries(g *gateway) libraries {
	return libraries{g: g}
}
