package overfin

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/files"
)

// A site folder that is, holds or lies in one of Overfin's own folders is
// refused: served whole, it would serve the database and the key.
func TestSiteFolderNotOwn(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	web := filepath.Join(root, "web")
	os.MkdirAll(data, 0o700)
	os.MkdirAll(web, 0o700)
	saved := files.Own
	files.Own = []string{data}
	defer func() { files.Own = saved }()
	open := func(http.ResponseWriter, *http.Request) bool { return true }
	for _, dir := range []string{root, data, "/"} {
		if h, err := newSite(config.Site{Serve: dir}, open); err == nil || h != nil {
			t.Errorf("%s: served", dir)
		}
	}
	if h, err := newSite(config.Site{Serve: web}, open); err != nil || h == nil {
		t.Errorf("%s: %v", web, err)
	}
}
