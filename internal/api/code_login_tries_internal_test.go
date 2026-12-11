package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// A login made through a screen code confirming the password counts
// against the email's cap from anywhere: a stolen login cookie could make
// many, each with tries of its own. A login with a password typed on its
// device is still counted by itself alone.
func TestCodeLoginTriesCountPerEmail(t *testing.T) {
	m := &Managed{DeviceKey: []byte("0123456789abcdef0123456789abcdef")}
	m.init()
	now := time.Now()
	for i := range passwordTriesAll {
		m.mayTry("ann@example.org", fmt.Sprintf("198.51.%d.%d", i/250, i%250), now)
	}
	if m.mayTry("ann@example.org", confirmingClient(&store.Login{ID: "lg_1", ByCode: true}), now) {
		t.Error("a screen code's login tries past the email's cap")
	}
	if !m.mayTry("ann@example.org", confirmingClient(&store.Login{ID: "lg_2"}), now) {
		t.Error("a login with its password typed is locked out")
	}
}
