package playback

import (
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
)

// A playback whose start took longer than the idle limit isn't born
// expired: its start counts as activity.
func TestBeginAfterSlowStart(t *testing.T) {
	now := time.Now()
	tk := NewTickets(time.Hour)
	s := &Stream{AccountID: "a1", ProfileID: "p1", SessionID: "s1",
		Delivery: &delivery.Started{Plan: &delivery.Plan{}}}
	if _, err := tk.Admit(s, 0, now, Limits{}, ""); err != nil {
		t.Fatal(err)
	}
	began := now.Add(tk.IdleLimit + time.Second)
	if _, gone := tk.Begin(s, &delivery.Started{Plan: &delivery.Plan{}, Protocol: wire.ProtocolHLS}, nil, began); gone != nil {
		t.Fatalf("ended while starting: %v", gone.Reason)
	}
	if _, ok := tk.ByTicket(s.Ticket, "s1", "p1", began); !ok {
		t.Error("just begun, its ticket is refused as idle")
	}
	if _, e, _ := tk.ByID(s.ID, "p1", began); e != nil {
		t.Errorf("just begun, ByID says it ended: %s", e.Reason)
	}
}
