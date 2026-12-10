package copies

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/msfp-io/msfp-go/describe"
	"github.com/overfin/server/internal/files"
)

// A file renamed or removed between its listing and the probe's own open
// (as msfp-go words it, the path taken off) is read again next pass, not
// marked failed for a week; a probe that fails on the file is.
func TestPassingFailures(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{errChanged, true},
		{files.ErrUnreadable, true},
		{fmt.Errorf("describe: resolving the path: %w", syscall.ENOENT), true},
		{fmt.Errorf("describe: opening the file: %w", syscall.ENOENT), true},
		{fmt.Errorf("%w: exit status 1", describe.ErrProbe), false},
		{errors.New("anything else"), false},
		{nil, false},
	} {
		if got := passing(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
