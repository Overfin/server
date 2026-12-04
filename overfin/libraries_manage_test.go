package overfin

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// libSetup is library management on a fresh database, the folders that
// exist being those given.
func libSetup(t *testing.T, folders ...string) libraries {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{5}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &gateway{sh: &shared{db: st}, cfg: &config.Config{}}
	stat := func(path string) (fs.FileInfo, error) {
		if !slices.Contains(folders, path) {
			return nil, fs.ErrNotExist
		}
		return os.Stat(os.TempDir())
	}
	return libraries{g: g, stat: stat}
}

func isProblem(err error, has string) bool {
	var p admin.Problem
	return errors.As(err, &p) && strings.Contains(string(p), has)
}

func TestLibraryAddAndRemove(t *testing.T) {
	ctx := context.Background()
	l := libSetup(t, "/media/films", "/media/more")
	if err := l.Add(ctx, "Films", "films", []string{"/media/films"}); err != nil {
		t.Fatal(err)
	}
	list, err := l.List(ctx)
	if err != nil || len(list) != 1 || list[0].Kind != "films" || !slices.Equal(list[0].Folders, []string{"/media/films"}) {
		t.Errorf("list: %+v %v", list, err)
	}
	libs, _ := l.g.sh.db.MediaLibraries(ctx)
	if len(libs) != 1 || len(libs[0].ID) != 32 {
		t.Errorf("its ID: %+v", libs)
	}
	// The same name again, a folder Overfin doesn't see: problems, nothing
	// made.
	if err := l.Add(ctx, "Films", "films", []string{"/media/more"}); !isProblem(err, "already") {
		t.Errorf("same name: %v", err)
	}
	if err := l.Add(ctx, "Other", "series", []string{"/nowhere"}); !isProblem(err, "doesn't exist") {
		t.Errorf("missing folder: %v", err)
	}
	if err := l.Remove(ctx, "Nothing"); !isProblem(err, "no library") {
		t.Errorf("remove a library that isn't: %v", err)
	}
	if err := l.Remove(ctx, "Films"); err != nil {
		t.Fatal(err)
	}
	if list, _ := l.List(ctx); len(list) != 0 {
		t.Errorf("after remove: %+v", list)
	}
}

// A change: the folders and the name changed, the ID kept; a new name
// already taken, or a folder Overfin doesn't see, is refused before
// anything changes.
func TestLibraryChange(t *testing.T) {
	ctx := context.Background()
	l := libSetup(t, "/media/films", "/media/more", "/media/series")
	const films = "0123456789abcdef0123456789abcdef"
	l.g.sh.db.SetMediaLibraries(ctx, []store.MediaLibrary{{ID: films, Name: "Films", Kind: "films", Folders: []string{"/media/films"}},
		{ID: strings.Repeat("e", 32), Name: "Series", Kind: "series", Folders: []string{"/media/series"}}})

	if err := l.Change(ctx, "Films", "Series", []string{"/media/more"}); !isProblem(err, "already") {
		t.Fatalf("a name taken: %v", err)
	}
	if err := l.Change(ctx, "Films", "", []string{"/gone"}); !isProblem(err, "doesn't exist") {
		t.Errorf("missing folder: %v", err)
	}
	if lib, _ := l.find(ctx, "Films"); !slices.Equal(lib.Folders, []string{"/media/films"}) {
		t.Errorf("a refused change changed it: %+v", lib)
	}

	if err := l.Change(ctx, "Films", "Movies", []string{"/media/more"}); err != nil {
		t.Fatal(err)
	}
	lib, err := l.find(ctx, "Movies")
	if err != nil || lib.ID != films || !slices.Equal(lib.Folders, []string{"/media/more"}) {
		t.Errorf("after the change: %+v %v", lib, err)
	}
	// A rename alone keeps the folders.
	if err := l.Change(ctx, "Movies", "Films", nil); err != nil {
		t.Fatal(err)
	}
	if lib, _ := l.find(ctx, "Films"); lib.ID != films || !slices.Equal(lib.Folders, []string{"/media/more"}) {
		t.Errorf("rename alone: %+v", lib)
	}
	if err := l.Change(ctx, "Nothing", "X", nil); !isProblem(err, "no library") {
		t.Errorf("a library that isn't: %v", err)
	}
}
