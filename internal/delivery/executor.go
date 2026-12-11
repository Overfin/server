package delivery

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/subtitles"
)

// Executor carries out plays of the copy index's copies.
type Executor struct {
	// Maker makes remuxes and transcodes; nil: only files are served.
	Maker Maker
	// Path is where a version's file is, as the index lists it. It's only
	// ever opened through Libraries' checks (rule 78), and never logged or
	// kept but in the playback's memory.
	Path func(ctx context.Context, itemID, sourceID string) (string, error)
	// Libraries are the libraries' folders, the only ones read.
	Libraries func(ctx context.Context) (files.Libraries, error)
	// Fingerprint is a version's file's fingerprint (files.Cache's).
	Fingerprint func(ctx context.Context, itemID, sourceID string, f *files.File) (string, error)
	// SubtitleFile is where a subtitle file beside a version is, as the
	// index lists it (its stream index there): opened, like Path, only
	// through Libraries' checks, never logged or kept.
	SubtitleFile func(ctx context.Context, itemID, sourceID string, index int) (string, error)
	// Subtitles reads stretches of subtitle tracks (a subtitles.Reader);
	// nil: none is read.
	Subtitles SubtitleReader
	// OriginalFile is the operator's switch "players may get the original
	// file" (on by default), for Overfin's own players; nil: on.
	OriginalFile func() bool
}

// SubtitleReader reads stretches of subtitle tracks from open files
// (subtitles.Reader).
type SubtitleReader interface {
	Stretch(ctx context.Context, file *os.File, size int64, t subtitles.Track, from, to float64, max int) ([]byte, error)
}

// Request is a play as the executor reads it: MSFP's play request (its
// track IDs checked by the caller), the cap in effect (the profile's or
// the pairing's, the server's, the request's: the lowest; 0 for none),
// and whose it is: Own for Overfin's own players (never a burned
// subtitle: rule 17), else a paired server's, MayBurn its operator's
// burn-in switch (off by default).
type Request struct {
	Play    wire.PlayRequest
	CapKbps int
	Own     bool
	MayBurn bool
}

// Plan is what a play makes of a copy, decided before anything starts:
// the audio track played, what is served of each stream (wire.Served),
// the kind made, and what is converted. VideoConverted takes a transcode
// slot; a playback whose video is copied (a remux, or only its audio
// converted) counts as a stream only (D8, revised).
type Plan struct {
	Copy           store.IndexedCopy
	Audio          string
	Served         wire.Served
	Kind           string
	VideoConverted bool
	AudioConverted bool
	StartMs        int64
	// order is what the Maker is asked; nil for a file.
	order *Order
}

// Method is the play answer's method: direct, remux or transcode. A
// transcode asked with both streams copied is still one (MSFP's method is
// the delivery's, as wire.Serve gives it; the engine refuses another);
// what counts as converting is VideoConverted.
func (p *Plan) Method() string {
	switch {
	case p.Kind == KindFile:
		return wire.MethodDirect
	case p.VideoConverted || p.AudioConverted || p.Served.Method == wire.MethodTranscode:
		return wire.MethodTranscode
	}
	return wire.MethodRemux
}

// Order is what the Maker will be asked (a copy of it); nil for a file.
func (p *Plan) Order() *Order {
	if p.order == nil {
		return nil
	}
	o := *p.order
	return &o
}

// hasPicture says whether a copy is a video: its picture's facts, or its
// media type when they aren't known (a minimal copy).
func hasPicture(c wire.Copy) bool {
	return c.Video != nil || strings.HasPrefix(c.MediaType, "video/")
}

// Plan decides what a play makes of c, or refuses it: MSFP Media's
// refusals (wire.Serve: 409 delivery-refused for the delivery, 409
// target-refused for a target), and Overfin's own (targets refused as
// target-refused, the rest as delivery-refused): a file Overfin
// hasn't read (a minimal copy) never served or copied as it is, the
// original file only when the operator lets players have it, no burned
// subtitles (never for own players; for peers only with the operator's
// switch, and no Maker burns yet), HDR to SDR only with tone mapping, an
// audio track the copy's map doesn't have.
func (e *Executor) Plan(ctx context.Context, c store.IndexedCopy, r Request) (*Plan, error) {
	req := r.Play
	if req.Transcode != nil && req.Transcode.BurnSubtitle != "" {
		switch {
		case r.Own:
			return nil, targetRefused("burned-subtitles")
		case !r.MayBurn:
			return nil, targetRefused("burn-in-off")
		}
		return nil, targetRefused("burn-in-not-made")
	}
	facts := c.Facts
	facts.ID, facts.ETag = c.CopyID, c.ETag
	audio := wire.DefaultAudio(facts.AudioTracks, req.AudioTrack)
	var enc Encoders
	if req.Delivery != wire.DeliveryFile {
		if e.Maker == nil {
			return nil, refused("no-maker")
		}
		var err error
		if enc, err = e.Maker.Encoders(ctx); err != nil {
			return nil, busy("encoders-unknown")
		}
	}
	served, err := wire.Serve(req, facts, audio, r.CapKbps, enc.Wire())
	if err != nil {
		if rf := AsRefusal(err); rf != nil {
			return nil, rf
		}
		return nil, err
	}
	p := &Plan{Copy: c, Audio: audio, Served: served, StartMs: min(max(req.StartPositionMs, 0), max(facts.DurationMs, 0))}
	picture := hasPicture(facts)
	switch {
	case req.Delivery == wire.DeliveryFile:
		switch {
		case c.Minimal:
			return nil, refused("not-read")
		case c.Parts > 1:
			return nil, refused("several-files") // a stacked film is read as one only by ffmpeg
		case r.Own && e.OriginalFile != nil && !e.OriginalFile():
			return nil, refused("original-file-off")
		case e.Path == nil || e.Libraries == nil || e.Fingerprint == nil:
			return nil, refused("no-files")
		}
		p.Kind = KindFile
		return p, nil
	case c.Minimal && (served.Video == wire.CodecCopy || served.Audio == wire.CodecCopy):
		return nil, refused("not-read") // its facts are the listing's: never copied as they are
	}
	// A picture whose facts aren't known (a minimal copy) is converted:
	// to the codec asked, else the baseline's.
	videoOut := served.Video
	if facts.Video == nil && picture {
		if t := req.Transcode; t != nil && t.VideoCodec == wire.CodecCopy {
			return nil, targetRefused("not-read")
		}
		videoOut = wire.BaselineVideo
		if t := req.Transcode; req.Delivery == wire.DeliveryTranscode && t != nil && t.VideoCodec != "" && t.VideoCodec != wire.CodecCopy {
			videoOut = t.VideoCodec
		}
		if !slices.Contains(enc.Wire().Video, videoOut) && videoOut != wire.BaselineVideo {
			return nil, targetRefused("video-codec-not-made")
		}
	}
	// A stacked film (several files) is read as one by ffmpeg, converted
	// only: copied, each part's keyframes and times would be its own.
	audioOut := served.Audio
	if c.Parts > 1 {
		if picture && videoOut == wire.CodecCopy {
			videoOut = wire.BaselineVideo
			if t := req.Transcode; t != nil && t.VideoCodec != "" && t.VideoCodec != wire.CodecCopy && slices.Contains(enc.Wire().Video, t.VideoCodec) {
				videoOut = t.VideoCodec
			}
		}
		if audioOut == wire.CodecCopy {
			audioOut = wire.BaselineAudio
		}
	}
	p.VideoConverted = picture && videoOut != wire.CodecCopy
	p.AudioConverted = audio != "" && audioOut != wire.CodecCopy
	p.Kind = KindRemux
	if p.VideoConverted || p.AudioConverted {
		p.Kind = KindTranscode
	}

	o := &Order{ItemID: c.ItemID, SourceID: c.SourceID, StartMs: p.StartMs}
	if audio != "" {
		index, ok := c.Streams[audio]
		if !ok {
			return nil, refused("track-not-mapped")
		}
		a := &AudioOrder{Index: index, Copy: !p.AudioConverted}
		if p.AudioConverted {
			a.Codec, a.Channels = audioOut, wire.BaselineChannels
			if served.Transcode != nil && served.Transcode.AudioChannels > 0 {
				a.Channels = served.Transcode.AudioChannels
			}
			if t := track(facts, audio); t != nil && t.Channels > 0 {
				a.Channels = min(a.Channels, t.Channels)
			}
			a.Channels = encoderChannels(a.Codec, a.Channels)
		}
		o.Audio = a
	}
	if picture {
		v := &VideoOrder{Copy: !p.VideoConverted}
		if p.VideoConverted {
			if err := e.convertVideo(v, videoOut, facts, served, o.Audio, req, r.CapKbps, enc); err != nil {
				return nil, err
			}
		}
		o.Video = v
	}
	segments, err := segmentsFor(p, o, facts, audio, req)
	if err != nil {
		return nil, err
	}
	o.Segments = segments
	p.order = o
	return p, nil
}

// convertVideo fills a converted picture's order: the codec, a height
// (the one asked, else the copy's; never above the copy's), a bitrate
// (the one asked, else one for the height; never above the cap, the
// audio's share left), tone mapped when an HDR picture is made SDR.
func (e *Executor) convertVideo(v *VideoOrder, codec string, facts wire.Copy, served wire.Served, audio *AudioOrder, req wire.PlayRequest, capKbps int, enc Encoders) error {
	v.Codec = codec
	var t wire.TranscodeTargets
	if served.Transcode != nil {
		t = *served.Transcode
	}
	// Heights as the picture is shown: a phone's video turned a quarter
	// (stored 1920x1080, shown 1080x1920) is 1920 high.
	sw, sh := shown(facts.Video)
	height := t.MaxHeight
	if sh > 0 && (height == 0 || height > sh) {
		height = sh
	}
	if height == 0 {
		height = 1080
	}
	v.MaxHeight = height
	kbps := t.MaxBitrateKbps
	if kbps == 0 {
		// By its shorter side: a picture standing up has a landscape
		// one's pixels, not a taller one's.
		side := height
		if sw > 0 && sw < sh {
			side = sw * height / sh
		}
		kbps = defaultKbps(side)
	}
	if limit := lowestPositive(capKbps, req.MaxBitrateKbps); limit > 0 {
		kbps = min(kbps, max(limit-audioKbps(audio), 100))
	}
	v.MaxBitrate = kbps * 1000
	hdr := facts.Video != nil && facts.Video.HighDynamicRange()
	keep := t.Range == wire.RangeKeep
	switch {
	case hdr && !keep && !enc.ToneMapping:
		return targetRefused("tone-mapping-off")
	case hdr && keep && !enc.KeepsHDR:
		return targetRefused("hdr-kept-needs-gpu")
	}
	v.ToneMap = hdr && !keep
	return nil
}

// defaultKbps is a converted picture's bitrate when none is asked: what
// its height needs.
func defaultKbps(height int) int {
	switch {
	case height <= 480:
		return 4_000
	case height <= 720:
		return 8_000
	case height <= 1080:
		return 16_000
	case height <= 1440:
		return 30_000
	}
	return 50_000
}

// audioKbps is the share of a cap the audio takes: converted, what the
// Maker makes it at (audioBitrate); copied, a generous guess; none, none.
func audioKbps(a *AudioOrder) int {
	switch {
	case a == nil:
		return 0
	case a.Copy:
		return 640
	}
	return audioBitrate(a.Codec, a.Channels) / 1000
}

func lowestPositive(values ...int) int {
	m := 0
	for _, v := range values {
		if v > 0 && (m == 0 || v < m) {
			m = v
		}
	}
	return m
}

func track(c wire.Copy, id string) *wire.CopyAudio {
	for i := range c.AudioTracks {
		if c.AudioTracks[i].ID == id {
			return &c.AudioTracks[i]
		}
	}
	return nil
}

// segmentsFor is the segment format of a remux or a transcode: a remux's
// as Serve read it from its media type; a transcode's from its media type
// when it names one (video/mp2t, video/mp4), else MPEG-TS for H.264 with
// what TS carries, fragmented MP4 for the rest.
func segmentsFor(p *Plan, o *Order, c wire.Copy, audio string, req wire.PlayRequest) (string, error) {
	var codecs []string
	if o.Video != nil {
		if o.Video.Copy {
			if c.Video != nil {
				codecs = append(codecs, c.Video.Codec)
			}
		} else {
			codecs = append(codecs, o.Video.Codec)
		}
	}
	if o.Audio != nil {
		if o.Audio.Copy {
			if t := track(c, audio); t != nil {
				codecs = append(codecs, t.Codec)
			}
		} else {
			codecs = append(codecs, o.Audio.Codec)
		}
	}
	ts := wire.Encoders{}.Carries(wire.SegmentsTS, codecs...)
	mp4 := wire.Encoders{}.Carries(wire.SegmentsMP4, codecs...)
	sub := p.Served.Segments
	if sub == "" && req.MediaType != "" {
		_, sub, _ = strings.Cut(req.MediaType, "/")
		if sub != wire.SegmentsTS && sub != wire.SegmentsMP4 {
			return "", targetRefused("segments")
		}
	}
	switch sub {
	case wire.SegmentsTS:
		if !ts {
			return "", targetRefused("segments-cannot-carry")
		}
		return SegmentsTS, nil
	case wire.SegmentsMP4:
		if !mp4 {
			return "", targetRefused("segments-cannot-carry")
		}
		return SegmentsMP4, nil
	}
	if ts && (o.Video == nil || len(codecs) > 0 && codecs[0] == wire.BaselineVideo) {
		return SegmentsTS, nil
	}
	if mp4 {
		return SegmentsMP4, nil
	}
	return "", targetRefused("segments-cannot-carry")
}

// Started is a delivery made: its plan, how it's served, and, for a
// remux or a transcode, its Maker's ID, what was made, Overfin's own
// master playlist and the media playlist made. A file's real path is kept
// in memory only, for its requests (never logged, never sent).
type Started struct {
	Plan     *Plan
	Protocol string // wire.ProtocolFile or wire.ProtocolHLS
	ID       string
	Made     *Made
	Master   []byte
	file     *opened
}

// opened is what a file delivery found when it started.
type opened struct {
	real      string
	size, mod int64
}

// Method is the play answer's method.
func (s *Started) Method() string { return s.Plan.Method() }

// Transcodes says whether it takes a transcode slot: its video is
// converted.
func (s *Started) Transcodes() bool { return s.Plan.VideoConverted }

// notApart are the subtitle formats never served apart (rule 17): DVD
// and DVB pictures.
var notApart = []string{"dvd_subtitle", "dvb_subtitle"}

// SubtitleServing is how this server serves a subtitle track of a copy
// apart, to its own players as to its peers: as MSFP serves its format
// (wire.ServeSubtitle), never DVD or DVB pictures (rule 17), nor a track
// Overfin can't read (Readable).
func SubtitleServing(format string, readable bool) wire.SubtitleServing {
	return wire.ServeSubtitle(format, "", !readable || slices.Contains(notApart, format))
}

// Readable says whether Overfin can read a copy's subtitle track: one in
// the file is (its ID is the file's stream); a file beside it, when the
// index's list of them names it (streams, the copy's map), as it's where
// Overfin learns its path.
func Readable(t wire.CopySubtitle, streams map[string]int) bool {
	_, listed := streams[t.ID]
	return !t.External || listed
}

// SubtitleServing is how the copy's subtitle track id is served apart
// (SubtitleServing); none for a track it hasn't.
func (s *Started) SubtitleServing(id string) wire.SubtitleServing {
	t, ok := s.Subtitle(id)
	if !ok {
		return wire.SubtitleServing{}
	}
	return SubtitleServing(t.Format, Readable(t, s.Plan.Copy.Streams))
}

// Subtitle is one of the copy's subtitle tracks, by its ID.
func (s *Started) Subtitle(id string) (wire.CopySubtitle, bool) {
	for _, t := range s.Plan.Copy.Facts.SubtitleTracks {
		if t.ID == id {
			return t, true
		}
	}
	return wire.CopySubtitle{}, false
}

// Start makes what p planned. The caller has counted the playback
// first. A file is checked to be the copy (its fingerprint, its size); a
// remux or a transcode is made by the Maker.
func (e *Executor) Start(ctx context.Context, p *Plan) (*Started, error) {
	if p.Kind == KindFile {
		f, err := e.openCopy(ctx, p.Copy)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return &Started{Plan: p, Protocol: wire.ProtocolFile,
			file: &opened{real: f.Real, size: f.Info.Size(), mod: f.Info.ModTime().UnixNano()}}, nil
	}
	if e.Maker == nil || p.order == nil {
		return nil, refused("no-maker")
	}
	o := *p.order
	o.Copy = p.Copy
	m, err := e.Maker.Start(ctx, o)
	if err != nil {
		return nil, err
	}
	return &Started{Plan: p, Protocol: wire.ProtocolHLS, ID: m.ID, Made: m, Master: Master(p.Copy.Facts, p.Audio, o, m)}, nil
}

// openCopy opens a copy's file through the path checks, and checks it is
// still the file the copy describes.
func (e *Executor) openCopy(ctx context.Context, c store.IndexedCopy) (*files.File, error) {
	path, err := e.Path(ctx, c.ItemID, c.SourceID)
	if err != nil {
		return nil, refused("file-unknown")
	}
	libs, err := e.Libraries(ctx)
	if err != nil {
		return nil, busy("libraries-unknown")
	}
	f, err := libs.Open(path)
	if err != nil {
		return nil, refused("file-refused")
	}
	fp, err := e.Fingerprint(ctx, c.ItemID, c.SourceID, f)
	if err != nil || fp != c.Fingerprint || f.Info.Size() != c.Size {
		f.Close()
		return nil, refused("file-changed")
	}
	return f, nil
}

// SubtitleStretch reads a stretch of one of a copy's subtitle tracks (id,
// s<n>) between two times (seconds of the file's time), at most max
// bytes: text as WebVTT, pictures (PGS) as a .sup stream, read by Overfin
// itself (package subtitles). The video's file is checked to be the
// copy's first; a track in it is its stream n (the copy's own probe's
// numbering), a file beside it is the one the index's list names.
func (e *Executor) SubtitleStretch(ctx context.Context, c store.IndexedCopy, id string, from, to float64, max int) ([]byte, error) {
	var track wire.CopySubtitle
	found := false
	for _, t := range c.Facts.SubtitleTracks {
		if t.ID == id {
			track, found = t, true
		}
	}
	index, err := strconv.Atoi(strings.TrimPrefix(id, "s"))
	if !found || err != nil || !Readable(track, c.Streams) {
		return nil, refused("track-unknown")
	}
	if e.Subtitles == nil {
		return nil, refused("no-subtitle-reader")
	}
	f, err := e.openCopy(ctx, c)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	t := subtitles.Track{Index: index, Pictures: wire.ServeSubtitle(track.Format, "", false).Pictures}
	file, size := f.File, f.Info.Size()
	if track.External {
		if e.SubtitleFile == nil {
			return nil, refused("subtitle-file-unknown")
		}
		path, err := e.SubtitleFile(ctx, c.ItemID, c.SourceID, c.Streams[id])
		if err != nil {
			return nil, refused("subtitle-file-unknown")
		}
		libs, err := e.Libraries(ctx)
		if err != nil {
			return nil, busy("libraries-unknown")
		}
		sf, err := libs.Open(path)
		if err != nil {
			return nil, refused("subtitle-file-refused")
		}
		defer sf.Close()
		t = subtitles.Track{External: true, Pictures: t.Pictures, Format: track.Format}
		file, size = sf.File, sf.Info.Size()
	}
	return e.Subtitles.Stretch(ctx, file, size, t, from, to, max)
}

// Stop ends a delivery at its Maker; a file has nothing to stop.
func (e *Executor) Stop(ctx context.Context, s *Started) error {
	if s == nil || s.ID == "" || e.Maker == nil {
		return nil
	}
	return e.Maker.Stop(ctx, s.ID)
}

// Ping keeps a delivery alive at its Maker; ErrGone when it's over.
func (e *Executor) Ping(ctx context.Context, s *Started) error {
	if s == nil || s.ID == "" || e.Maker == nil {
		return nil
	}
	return e.Maker.Ping(ctx, s.ID)
}

// Clear ends every delivery at the Maker (Overfin starting).
func (e *Executor) Clear(ctx context.Context) error {
	if e.Maker == nil {
		return nil
	}
	return e.Maker.Clear(ctx)
}

// errOver is a file's read once its playback is over.
var errOver = errors.New("delivery: the playback is over")
