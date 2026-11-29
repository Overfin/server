package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/overfin/server/internal/playback"
)

// A response keeps its playback in use only while bytes flow: one held
// open with nothing going out (a paused player, its buffer full) lets the
// playback idle out (rule 45). The playback's end ends the response.
func TestKeepInUse(t *testing.T) {
	defer func(d time.Duration) { inUseEvery = d }(inUseEvery)
	inUseEvery = 10 * time.Millisecond
	tk := playback.NewTickets(time.Hour)
	tk.IdleLimit = 150 * time.Millisecond
	pb := Playback{Tickets: tk}
	open := func() (*playback.Stream, context.Context, func()) {
		s := &playback.Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
		tk.Add(s, 0, time.Now())
		ctx, cancel := context.WithCancel(context.Background())
		return s, ctx, cancel
	}

	held, ctx, cancel := open()
	defer cancel()
	pb.keepInUse(ctx, cancel, held, httptest.NewRecorder())
	flowing, ctx2, cancel2 := open()
	defer cancel2()
	w := pb.keepInUse(ctx2, cancel2, flowing, httptest.NewRecorder())
	for range 30 {
		w.Write([]byte("bytes"))
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := tk.ByTicket(held.Ticket, "sess_a", "prof_a", time.Now()); ok {
		t.Error("a response held open with nothing flowing kept its playback in use")
	}
	if _, ok := tk.ByTicket(flowing.Ticket, "sess_a", "prof_a", time.Now()); !ok {
		t.Error("a flowing response didn't keep its playback in use")
	}
	tk.Remove(flowing, "stopped", "", time.Now())
	select {
	case <-ctx2.Done():
	case <-time.After(time.Second):
		t.Error("the playback's end didn't end its response")
	}
}
