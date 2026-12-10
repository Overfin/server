package delivery

import (
	"context"
	"testing"

	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/files"
)

// Converted audio gets a channel count its encoder takes: ffmpeg refuses
// E-AC-3 in 7.1 (every segment failed), MP3 past stereo, Opus in 4.0.
func TestConvertedAudioChannelsTheEncoderTakes(t *testing.T) {
	m := &fakeMaker{enc: Encoders{Video: []string{"h264"}, Audio: []string{"aac", "eac3", "mp3", "opus"}}}
	e := &Executor{Maker: m, Path: func(context.Context, string, string) (string, error) { return "", nil },
		Libraries:   func(context.Context) (files.Libraries, error) { return files.Libraries{}, nil },
		Fingerprint: func(context.Context, string, string, *files.File) (string, error) { return "", nil }}
	for _, tc := range []struct {
		codec    string
		from, to int
	}{{"eac3", 8, 6}, {"mp3", 6, 2}, {"opus", 4, 2}, {"opus", 8, 8}, {"aac", 8, 8}} {
		c := sdrCopy()
		c.Facts.AudioTracks[0].Codec, c.Facts.AudioTracks[0].Codecs = "truehd", ""
		c.Facts.AudioTracks[0].Channels = tc.from
		p := plan(t, e, c, Request{Play: wire.PlayRequest{Delivery: wire.DeliveryTranscode, AudioTrack: "a1",
			Transcode: &wire.TranscodeTargets{VideoCodec: wire.CodecCopy, AudioCodec: tc.codec, AudioChannels: 8}}})
		if o := p.Order(); o == nil || o.Audio == nil || o.Audio.Codec != tc.codec || o.Audio.Channels != tc.to {
			t.Errorf("%s from %d channels: %+v, want %d", tc.codec, tc.from, p.Order().Audio, tc.to)
		}
	}
}
