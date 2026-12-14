package admin

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/store"
)

// Now playing: the live view. Who's watching what, how it's served, and a
// way to stop it; the downloads under way apart (MSFP Media playing 6:
// this server's own accounts' and paired servers'). Read from memory when
// the page asks, never kept (rule 60).

// Playing gives the playbacks running now, and stops one.
type Playing interface {
	// NowPlaying lists the live playbacks, oldest first, and the limit on
	// conversions running at once (0: none).
	NowPlaying() (live []playback.Live, maxTranscodes int)
	// EndPlayback stops a playback; its player says an administrator
	// stopped it. False when it had already ended.
	EndPlayback(id string) bool
	// EndPlaybacksOf stops an account's playbacks, or one session's of it
	// (sessionID not empty): ended, disabled, deleted, given other limits.
	EndPlaybacksOf(accountID, sessionID string)
}

type playingJSON struct {
	ID      string `json:"id"`
	Account struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
	Profile string `json:"profile,omitempty"`
	Device  string `json:"device,omitempty"`
	Title   string `json:"title,omitempty"`
	Method  string `json:"method"`
	// Delivery, for a playback the executor serves: file, remux or
	// transcode, and what it converts (video, audio).
	Delivery string   `json:"delivery,omitempty"`
	Converts []string `json:"converts,omitempty"`
	// Reason is why the player chose that delivery, a closed code
	// (playback.Reasons) for the panel to translate; VideoCodec and HDR,
	// with Height, what the copy's label is made of.
	Reason      string `json:"reason,omitempty"`
	VideoCodec  string `json:"videoCodec,omitempty"`
	HDR         bool   `json:"hdr,omitempty"`
	Height      int    `json:"height,omitempty"`
	BitrateKbps int    `json:"bitrateKbps,omitempty"`
	PositionMs  int64  `json:"positionMs"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	Paused      bool   `json:"paused"`
	StartedAt   string `json:"startedAt"`
}

func (p *Panel) playing(w http.ResponseWriter, r *http.Request, _ *session) {
	ctx := r.Context()
	live, maxTranscodes := p.Playing.NowPlaying()
	var people map[string]connector.Person
	if p.Directory != nil && len(live) > 0 {
		people, _ = p.Directory.People(ctx) // names are a bonus: without them, labels
	}
	names := map[string]string{}    // account names, by ID
	profiles := map[string]string{} // profile names, by ID
	out, downloads := []playingJSON{}, []playingJSON{}
	transcodes := 0
	for _, l := range live {
		s := l.Stream
		if peerID, ok := strings.CutPrefix(s.AccountID, playback.PeerPrefix); ok {
			// A paired server's viewer: that server, never a person here.
			if _, ok := names[s.AccountID]; !ok {
				names[s.AccountID] = "Paired server"
				if name, err := p.Store.PeerName(ctx, peerID); err == nil {
					names[s.AccountID] = name + " (paired server)"
				}
			}
		}
		if _, ok := names[s.AccountID]; !ok {
			a, err := p.Store.AccountByID(ctx, s.AccountID)
			if errors.Is(err, store.ErrNotFound) {
				a = &store.Account{Label: "Deleted account"} // its playback ends shortly
			} else if err != nil {
				p.fail(w, "listing what's playing", err)
				return
			}
			prs, err := p.Store.Profiles(ctx, s.AccountID)
			if err != nil {
				p.fail(w, "listing what's playing", err)
				return
			}
			owner := ""
			for _, pr := range prs {
				profiles[pr.ID] = pr.Name
				if pr.Owner {
					owner = pr.Name
				}
			}
			names[s.AccountID] = accountName(people[a.Subject], a.Label, owner)
		}
		pj := playingJSON{ID: s.ID, Profile: profiles[s.ProfileID], Device: s.Device, Title: l.Title, Method: l.Method,
			PositionMs: l.PositionMs, DurationMs: s.DurationMs(), Paused: l.Paused, StartedAt: l.Started.Format(time.RFC3339)}
		pj.Account.ID, pj.Account.Name = s.AccountID, names[s.AccountID]
		if rm := s.Remote; rm != nil && rm.Copy.Video != nil {
			pj.Height, pj.VideoCodec, pj.HDR = rm.Copy.Video.Height, rm.Copy.Video.Codec, rm.Copy.Video.HighDynamicRange()
		}
		if playback.KnownReason(s.Reason) {
			pj.Reason = s.Reason
		}
		if d := s.Delivery; d != nil {
			c := d.Plan.Copy
			pj.Delivery, pj.DurationMs = d.Plan.Kind, c.Facts.DurationMs
			if c.Facts.DurationMs > 0 {
				pj.BitrateKbps = int(c.Facts.Size * 8 / c.Facts.DurationMs)
			}
			if v := c.Facts.Video; v != nil {
				pj.Height, pj.VideoCodec, pj.HDR = v.Height, v.Codec, v.HighDynamicRange()
			}
			if d.Plan.VideoConverted {
				pj.Converts = append(pj.Converts, "video")
			}
			if d.Plan.AudioConverted {
				pj.Converts = append(pj.Converts, "audio")
			}
		}
		// A transcode slot: the video converted (an audio-only
		// conversion counts as a stream).
		if l.Transcodes {
			transcodes++
		}
		if l.Download {
			// Nothing plays: no position, no pause.
			pj.PositionMs, pj.Paused = 0, false
			downloads = append(downloads, pj)
			continue
		}
		out = append(out, pj)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "downloads": downloads, "transcodes": transcodes,
		"maxTranscodes": maxTranscodes})
}

// accountName is what the panel calls an account: the person's name at the
// identity provider, else the operator's label, else its owner profile's.
func accountName(person connector.Person, label, owner string) string {
	for _, n := range []string{person.Name, person.Username, label, owner} {
		if n != "" {
			return n
		}
	}
	return "Unnamed"
}

func (p *Panel) stopPlaying(w http.ResponseWriter, r *http.Request, s *session) {
	id := r.PathValue("id")
	if !p.Playing.EndPlayback(id) {
		notFound(w, "That playback has already ended")
		return
	}
	p.Logger.Info("a playback was stopped in the control panel", "playback", id, "by", s.logID)
	w.WriteHeader(http.StatusNoContent)
}
