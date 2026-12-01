package overfin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/C0PT3R/reelid/analyse"
	"github.com/msfp-io/msfp-go"
	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/jellyfin"
	"github.com/overfin/server/internal/jfsettings"
	"github.com/overfin/server/internal/store"
)

// libraries manages Overfin's libraries for the control panel: kept by
// Overfin (store.MediaLibraries), and written to its Jellyfin, whose
// transcoder still has to know the files. Until Overfin reads its
// libraries itself, a library's ID is its Jellyfin library's. own are
// folders the folder chooser leaves out: the backend's own, which aren't
// media.
type libraries struct {
	g   *gateway
	own map[string]bool
	// stat is os.Stat; tests give their own.
	stat func(string) (fs.FileInfo, error)
}

// backendFolders are the backend image's own folders (backend/Dockerfile):
// Overfin's data, secrets and pairing, Jellyfin's settings and cache.
var backendFolders = map[string]bool{"/data": true, "/secrets": true, "/pairing": true, "/config": true, "/cache": true}

// kinds are the libraries Overfin makes, by Jellyfin's names for them.
var kinds = map[string]string{"films": "movies", "series": "tvshows"}

func (l libraries) client() (*jellyfin.Client, jellyfin.Auth) {
	l.g.mu.Lock()
	defer l.g.mu.Unlock()
	return l.g.sh.jf, jellyfin.Auth{Token: l.g.cfg.Secrets.JellyfinAdminKey, DeviceID: "overfin-admin"}
}

// List is Overfin's libraries, each with Jellyfin's scan of it when
// Jellyfin answers (it still reads them for its transcoder).
func (l libraries) List(ctx context.Context) ([]admin.MediaLibrary, error) {
	libs, err := l.g.sh.db.MediaLibraries(ctx)
	if err != nil {
		return nil, err
	}
	scans := map[string]jellyfin.Library{}
	jf, a := l.client()
	if theirs, err := jf.AllLibraries(ctx, a); err == nil {
		for _, t := range theirs {
			scans[t.Name] = t
		}
	}
	out := make([]admin.MediaLibrary, 0, len(libs))
	for _, lib := range libs {
		t := scans[lib.Name]
		out = append(out, admin.MediaLibrary{Name: lib.Name, Kind: lib.Kind, Folders: lib.Folders, Scanning: t.Scanning, Progress: t.Progress})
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

// exist checks that each folder is one, as Overfin sees it.
func (l libraries) exist(folders []string) error {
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
	}
	return nil
}

// jellyfinID is the ID Jellyfin gave the library named name; "" while it
// has none yet.
func (l libraries) jellyfinID(ctx context.Context, name string) (string, error) {
	jf, a := l.client()
	libs, err := jf.AllLibraries(ctx, a)
	if err != nil {
		return "", err
	}
	for _, lib := range libs {
		if lib.Name == name {
			return lib.ID, nil
		}
	}
	return "", nil
}

func (l libraries) Add(ctx context.Context, name, kind string, folders []string) error {
	if _, err := l.find(ctx, name); err == nil {
		return admin.Problem("There's a library named " + name + " already.")
	}
	if err := l.exist(folders); err != nil {
		return err
	}
	choices, err := l.g.choices(ctx)
	if err != nil {
		return err
	}
	jf, a := l.client()
	// Overfin's settings from the start, then a first scan.
	if err := jf.AddLibrary(ctx, a, name, kinds[kind], folders, jfsettings.LibraryOptions(choices)); jellyfin.IsStatus(err, http.StatusBadRequest) {
		// A folder it lists but may not read, for one.
		return admin.Problem("Jellyfin can't use these folders: check that it may read them.")
	} else if err != nil {
		return err
	}
	id, err := l.jellyfinID(ctx, name)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("overfin: Jellyfin made the library but gave it no ID")
	}
	if err := l.g.sh.db.PutMediaLibrary(ctx, store.MediaLibrary{ID: id, Name: name, Kind: kind, Folders: folders}); err != nil {
		return err
	}
	return jf.ScanLibraries(ctx, a)
}

func (l libraries) Change(ctx context.Context, name, newName string, folders []string) error {
	lib, err := l.find(ctx, name)
	if err != nil {
		return err
	}
	jf, a := l.client()
	// The new name is checked first: refused after the folders changed,
	// the change would be half made while the panel says nothing was.
	if newName != "" && newName != name {
		if _, err := l.find(ctx, newName); err == nil {
			return admin.Problem("There's a library named " + newName + " already.")
		}
	}
	if folders != nil {
		if err := l.exist(folders); err != nil {
			return err
		}
		if err := l.setJellyfinFolders(ctx, name, lib.Folders, folders); err != nil {
			return err
		}
		lib.Folders = folders
		if err := l.g.sh.db.PutMediaLibrary(ctx, lib); err != nil {
			return err
		}
	}
	if newName != "" && newName != name {
		if err := jf.RenameLibrary(ctx, a, name, newName); err != nil {
			return err
		}
		lib.Name = newName
		if err := l.g.sh.db.PutMediaLibrary(ctx, lib); err != nil {
			return err
		}
		// Jellyfin's ID for a library comes from its name: renamed, it has
		// another. Overfin's library and what names it by its ID
		// (profiles' libraries, category rules, what's offered to paired
		// servers) follow it.
		if id, err := l.jellyfinID(ctx, newName); err == nil && id != "" && id != lib.ID {
			if err := l.g.sh.db.ReplaceLibraryID(ctx, lib.ID, id); err != nil {
				return err
			}
		}
	}
	if folders != nil {
		return jf.ScanLibraries(ctx, a)
	}
	return nil
}

// setJellyfinFolders gives Jellyfin's library name the folders want,
// having had have.
func (l libraries) setJellyfinFolders(ctx context.Context, name string, have, want []string) error {
	jf, a := l.client()
	return l.setJellyfinFoldersWith(ctx, jf, a, name, have, want)
}

func (libraries) setJellyfinFoldersWith(ctx context.Context, jf *jellyfin.Client, a jellyfin.Auth, name string, have, want []string) error {
	for _, f := range want {
		if !slices.Contains(have, f) {
			if err := jf.AddLibraryFolder(ctx, a, name, f); jellyfin.IsStatus(err, http.StatusBadRequest) {
				return admin.Problem("Jellyfin can't use " + f + ": check that it may read it.")
			} else if err != nil {
				return err
			}
		}
	}
	for _, f := range have {
		if !slices.Contains(want, f) {
			if err := jf.RemoveLibraryFolder(ctx, a, name, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// Remove removes a library. Its offers, to paired servers and to groups,
// go first: Jellyfin's ID for a library comes from its name, so a
// library made later under the same name would otherwise be offered
// again, by itself (SECURITY.md rule 96). Withdrawn and not removed (a
// Jellyfin that refuses) fails safe.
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
	jf, a := l.client()
	if err := jf.RemoveLibrary(ctx, a, name); err != nil && !jellyfin.IsStatus(err, http.StatusNotFound) {
		return err
	}
	if err := l.g.sh.db.RemoveMediaLibrary(ctx, lib.ID); err != nil && !errors.Is(err, store.ErrNoLibrary) {
		return err
	}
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

func (l libraries) Scan(ctx context.Context) error {
	jf, a := l.client()
	return jf.ScanLibraries(ctx, a)
}

// Browse lists the folders in dir ("" is the top), as Overfin sees them,
// but its own.
func (l libraries) Browse(ctx context.Context, dir string) ([]string, error) {
	if dir == "" {
		dir = "/"
	}
	if !filepath.IsAbs(dir) {
		return nil, admin.Problem(dir + " isn't a full path.")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, admin.Problem(dir + " doesn't exist, as Overfin sees it.")
	}
	paths := []string{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if l.own[path] {
			continue
		}
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func newLibraries(g *gateway) libraries {
	return libraries{g: g, own: backendFolders}
}

// syncLibraries copies Overfin's libraries' folders from its Jellyfin,
// once (the libraries were Jellyfin's), then writes Overfin's libraries
// to Jellyfin: one it lacks is made, one whose folders differ gets
// Overfin's. Jellyfin's other libraries are left as they are.
//
// The copy keeps films, series and home videos (as films); a mixed one
// becomes films or series by what reelid finds in its folders; music and
// other kinds aren't copied (Overfin plays neither). Each library keeps
// its ID.
func syncLibraries(ctx context.Context, db *store.Store, jf *jellyfin.Client, a jellyfin.Auth, options jellyfin.Settings, logger *slog.Logger) error {
	theirs, err := jf.AllLibraries(ctx, a)
	if err != nil {
		return err
	}
	pending, err := db.LibrariesPending(ctx)
	if err != nil {
		return err
	}
	if pending {
		var copied []store.MediaLibrary
		for _, t := range theirs {
			kind := ""
			switch t.CollectionType {
			case "movies", "homevideos":
				kind = "films"
			case "tvshows":
				kind = "series"
			case "", "mixed":
				kind = kindOfFolders(t.Folders)
			}
			if kind == "" || t.ID == "" {
				continue
			}
			copied = append(copied, store.MediaLibrary{ID: t.ID, Name: t.Name, Kind: kind, Folders: t.Folders})
		}
		if err := db.SetMediaLibraries(ctx, copied); err != nil {
			return err
		}
		logger.Info("libraries copied from Jellyfin, now Overfin's", "libraries", len(copied))
	}
	ours, err := db.MediaLibraries(ctx)
	if err != nil {
		return err
	}
	byName := map[string]jellyfin.Library{}
	for _, t := range theirs {
		byName[t.Name] = t
	}
	for _, lib := range ours {
		t, ok := byName[lib.Name]
		switch {
		case !ok:
			if err := jf.AddLibrary(ctx, a, lib.Name, kinds[lib.Kind], lib.Folders, options); err != nil {
				return err
			}
			logger.Info("a library was written to Jellyfin", "library", lib.Name)
		case !sameFolders(t.Folders, lib.Folders):
			l := libraries{}
			if err := l.setJellyfinFoldersWith(ctx, jf, a, lib.Name, t.Folders, lib.Folders); err != nil {
				return err
			}
			logger.Info("a library's folders were written to Jellyfin", "library", lib.Name)
		}
	}
	return nil
}

func sameFolders(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// kindOfFolders is what a mixed library holds, by what reelid finds in
// its folders (their names only, no file opened): films or series, the
// kind of most of its videos; films when it can't tell.
func kindOfFolders(folders []string) string {
	count := map[analyse.TitleKind]int{}
	for _, f := range folders {
		var entries []analyse.Entry
		filepath.WalkDir(f, func(path string, d fs.DirEntry, err error) error {
			if err != nil || len(entries) >= 200_000 {
				return filepath.SkipDir
			}
			if d.Type().IsRegular() {
				rel, err := filepath.Rel(f, path)
				if err == nil {
					size := int64(0)
					if info, err := d.Info(); err == nil {
						size = info.Size()
					}
					entries = append(entries, analyse.Entry{Path: filepath.ToSlash(rel), Size: size})
				}
			}
			return nil
		})
		for _, t := range analyse.Analyse(entries).Titles {
			count[t.Kind] += len(t.Videos)
		}
	}
	if count[analyse.Show] > count[analyse.Film] {
		return "series"
	}
	return "films"
}
