package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/delivery"
)

// A playback taken over while its delivery still starts never plays: once
// made, its delivery is stopped (nothing else knows of it now), and its
// device is told who took over, never given a ticket that no longer works
// (rules 49 and 50).
func TestTakenOverWhileStarting(t *testing.T) {
	p := playedServer(t, options{maxStreams: 1})
	p.maker.mu.Lock()
	hold, holding := make(chan struct{}), make(chan struct{})
	p.maker.hold, p.maker.holding = hold, holding
	p.maker.mu.Unlock()
	type answer struct {
		code int
		body string
	}
	phone := make(chan answer, 1)
	go func() {
		req, _ := http.NewRequest("POST", p.srv.URL+"/api/v1/playback", strings.NewReader(`{"titleId":"title_movie_tmdb_949","versionId":"`+
			heatCopy+`","delivery":"transcode","transcode":{"videoCodec":"h264"},"device":"Phone"}`))
		req.Header.Set("Remote-User", subject)
		req.Header.Set("Content-Type", "application/json")
		res, err := client(p.srv, subject).Do(req)
		if err != nil {
			phone <- answer{body: err.Error()}
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		phone <- answer{res.StatusCode, string(b)}
	}()
	<-holding
	tv := startPlayback(t, p.srv, "TV") // its delivery made first: ID 1
	close(hold)
	got := <-phone
	var gone struct{ Type, TakenOverBy string }
	json.Unmarshal([]byte(got.body), &gone)
	if got.code != http.StatusGone || gone.Type != "playback-taken-over" || gone.TakenOverBy != "TV" {
		t.Errorf("the phone: %d %s", got.code, got.body)
	}
	phoneMade := fmt.Sprintf("%032x", 2)
	if !eventually(t, func() bool {
		p.maker.mu.Lock()
		defer p.maker.mu.Unlock()
		for _, id := range p.maker.stopped {
			if id == phoneMade {
				return true
			}
		}
		return false
	}) {
		t.Error("the phone's delivery, made after it was taken over, was never stopped")
	}
	if live := p.tickets.Live(time.Now()); len(live) != 1 || live[0].Stream.ID != tv {
		t.Errorf("live: %+v", live)
	}
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+tv); code != 200 {
		t.Errorf("the TV: %d", code)
	}
}

// A takeover stops the other device only once the new playback has
// started: a start the plugin refuses leaves it playing (rule 49).
func TestRefusedStartTakesNothingOver(t *testing.T) {
	p := playedServer(t, options{maxStreams: 1})
	tv := startPlayback(t, p.srv, "TV")
	p.maker.mu.Lock()
	p.maker.fail = &delivery.Refusal{Status: 409, Problem: "delivery-refused", Why: "no-encoder"}
	p.maker.mu.Unlock()
	code, body := post(t, p.srv, "/api/v1/playback", `{"titleId":"title_movie_tmdb_949","versionId":"`+heatCopy+
		`","delivery":"transcode","transcode":{"videoCodec":"hevc"},"device":"Phone"}`)
	if code != http.StatusConflict {
		t.Fatalf("the refused start: %d %s", code, body)
	}
	if code, body := getAs(t, p.srv, subject, "/api/v1/playback/"+tv); code != 200 {
		t.Errorf("the TV after a refused start elsewhere: %d %s", code, body)
	}
	time.Sleep(50 * time.Millisecond)
	if n := p.maker.stops(); n != 0 {
		t.Errorf("%d deliveries stopped", n)
	}
	// Started: the TV is taken over then.
	p.maker.mu.Lock()
	p.maker.fail = nil
	p.maker.mu.Unlock()
	startPlayback(t, p.srv, "Phone")
	code, body = getAs(t, p.srv, subject, "/api/v1/playback/"+tv)
	var gone struct{ Type, TakenOverBy string }
	json.Unmarshal([]byte(body), &gone)
	if code != http.StatusGone || gone.Type != "playback-taken-over" || gone.TakenOverBy != "Phone" {
		t.Errorf("the TV: %d %s", code, body)
	}
	if !eventually(t, func() bool { return p.maker.stops() == 1 }) {
		t.Error("the TV's delivery was not stopped")
	}
}
