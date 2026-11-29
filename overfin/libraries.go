package overfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/msfp-io/msfp-go"
	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/jellyfin"
	"github.com/overfin/server/internal/jfsettings"
)

// libraries manages the libraries of Overfin's own Jellyfin for the
// control panel, with the key Overfin made there. own are folders the
// folder chooser leaves out: in the backend, Jellyfin shares the
// container with Overfin, and its folders aren't media.
type libraries struct {
	g   *gateway
	own map[string]bool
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

func (l libraries) List(ctx context.Context) ([]admin.MediaLibrary, error) {
	jf, a := l.client()
	libs, err := jf.AllLibraries(ctx, a)
	if err != nil {
		return nil, err
	}
	out := make([]admin.MediaLibrary, 0, len(libs))
	for _, lib := range libs {
		kind := lib.CollectionType
		for k, ct := range kinds {
			if ct == lib.CollectionType {
				kind = k
			}
		}
		out = append(out, admin.MediaLibrary{Name: lib.Name, Kind: kind, Folders: lib.Folders, Scanning: lib.Scanning, Progress: lib.Progress})
	}
	return out, nil
}

// find is the library named name, or a problem saying there's none.
func (l libraries) find(ctx context.Context, name string) (jellyfin.Library, error) {
	jf, a := l.client()
	libs, err := jf.AllLibraries(ctx, a)
	if err != nil {
		return jellyfin.Library{}, err
	}
	i := slices.IndexFunc(libs, func(lib jellyfin.Library) bool { return lib.Name == name })
	if i < 0 {
		return jellyfin.Library{}, admin.Problem("There's no library named " + name + ".")
	}
	return libs[i], nil
}

// exist checks that Jellyfin sees each folder.
func (l libraries) exist(ctx context.Context, folders []string) error {
	jf, a := l.client()
	for _, f := range folders {
		if _, err := jf.Folders(ctx, a, f); jellyfin.IsStatus(err, http.StatusNotFound) {
			return admin.Problem(f + " doesn't exist, as Jellyfin sees it.")
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (l libraries) Add(ctx context.Context, name, kind string, folders []string) error {
	if _, err := l.find(ctx, name); err == nil {
		return admin.Problem("There's a library named " + name + " already.")
	}
	if err := l.exist(ctx, folders); err != nil {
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
		if err := l.exist(ctx, folders); err != nil {
			return err
		}
		for _, f := range folders {
			if !slices.Contains(lib.Folders, f) {
				if err := jf.AddLibraryFolder(ctx, a, name, f); jellyfin.IsStatus(err, http.StatusBadRequest) {
					return admin.Problem("Jellyfin can't use " + f + ": check that it may read it.")
				} else if err != nil {
					return err
				}
			}
		}
		for _, f := range lib.Folders {
			if !slices.Contains(folders, f) {
				if err := jf.RemoveLibraryFolder(ctx, a, name, f); err != nil {
					return err
				}
			}
		}
	}
	if newName != "" && newName != name {
		if err := jf.RenameLibrary(ctx, a, name, newName); err != nil {
			return err
		}
		// Jellyfin's ID for a library comes from its name: renamed, it has
		// another. What names it by its ID (profiles' libraries, category
		// rules, what's offered to paired servers) follows it.
		if renamed, err := l.find(ctx, newName); err == nil && renamed.ID != "" && lib.ID != "" && renamed.ID != lib.ID {
			if err := l.g.sh.db.ReplaceLibraryID(ctx, lib.ID, renamed.ID); err != nil {
				return err
			}
		}
	}
	if folders != nil {
		return jf.ScanLibraries(ctx, a)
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
	return jf.RemoveLibrary(ctx, a, name)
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

func (l libraries) Browse(ctx context.Context, dir string) ([]string, error) {
	jf, a := l.client()
	folders, err := jf.Folders(ctx, a, dir)
	if jellyfin.IsStatus(err, http.StatusNotFound) {
		return nil, admin.Problem(dir + " doesn't exist, as Jellyfin sees it.")
	}
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(folders))
	for _, f := range folders {
		if !l.own[f.Path] {
			paths = append(paths, f.Path)
		}
	}
	return paths, nil
}

func newLibraries(g *gateway) libraries {
	if backendMode {
		return libraries{g: g, own: backendFolders}
	}
	return libraries{g: g}
}
