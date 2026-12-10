package delivery

import (
	"context"
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/files"
)

// A phone's video, turned a quarter: sized as it's shown (ffmpeg turns
// it), and decoded on the processor, which turns it, never on the GPU.
func TestRotatedPicture(t *testing.T) {
	r := 90
	v := &wire.VideoStream{Codec: "h264", Width: 1280, Height: 720, Rotation: &r}
	o := &VideoOrder{Codec: "h264", MaxHeight: 480, MaxBitrate: 2_000_000}
	if h := outHeight(o, v); h != 480 || outWidth(v, h) != 270 {
		t.Errorf("at 480: %dx%d, want 270x480", outWidth(v, h), h)
	}
	// Shown 1080x1920: asked at 1080, it's scaled down.
	tall := &wire.VideoStream{Codec: "h264", Width: 1920, Height: 1080, Rotation: &r}
	if h := outHeight(&VideoOrder{MaxHeight: 1080}, tall); h != 1080 || outWidth(tall, h) != 606 {
		t.Errorf("a tall one at 1080: %dx%d, want 606x1080", outWidth(tall, h), h)
	}
	j := job{Demuxer: "mov", Order: Order{Segments: SegmentsMP4, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 4_000_000}},
		Video: tall, VideoIndex: 0, Dir: "/d"}
	for _, hw := range []Hardware{{}, nvidia, intel} {
		got := argsOf(t, j, hw)
		if strings.Contains(got, "-hwaccel ") || strings.Contains(got, "-noautorotate") {
			t.Errorf("%s: a rotated picture decoded on the GPU: %s", hw.API, got)
		}
		if !strings.Contains(got, "h=1080") {
			t.Errorf("%s: not scaled to 1080: %s", hw.API, got)
		}
	}
	// Not rotated: as before.
	flat := &wire.VideoStream{Codec: "h264", Width: 1920, Height: 1080}
	if h := outHeight(&VideoOrder{MaxHeight: 1080}, flat); h != 1080 || outWidth(flat, h) != 1920 {
		t.Errorf("not rotated: %dx%d", outWidth(flat, h), h)
	}
	if !nvidia.decodes(flat) {
		t.Error("an unrotated H.264 picture not decoded on the GPU")
	}
}

// 10-bit H.264 (Hi10P) is decoded on the processor: no GPU's decoder takes
// it, and the GPU's scaler then failed on the frames it fell back to.
func TestHi10PNotDecodedOnTheGPU(t *testing.T) {
	for _, hw := range []Hardware{nvidia, intel} {
		if hw.decodes(&wire.VideoStream{Codec: "h264", BitDepth: 10}) {
			t.Errorf("%s: Hi10P decoded on the GPU", hw.API)
		}
		if !hw.decodes(&wire.VideoStream{Codec: "h264", BitDepth: 8}) || !hw.decodes(&wire.VideoStream{Codec: "hevc", BitDepth: 10}) {
			t.Errorf("%s: 8-bit H.264 or 10-bit HEVC no longer decoded on the GPU", hw.API)
		}
	}
}

// A phone's video turned a quarter, asked at no height or above its own:
// converted at the height it's shown (1920), not its stored one (1080,
// which made it 606x1080), at a landscape 1080p's bitrate.
func TestRotatedPictureKeepsItsSize(t *testing.T) {
	m := &fakeMaker{enc: allEncoders}
	e := &Executor{Maker: m, Path: func(context.Context, string, string) (string, error) { return "", nil },
		Libraries:   func(context.Context) (files.Libraries, error) { return files.Libraries{}, nil },
		Fingerprint: func(context.Context, string, string, *files.File) (string, error) { return "", nil }}
	c := sdrCopy()
	r := 90
	c.Facts.Video.Rotation = &r
	for _, asked := range []int{0, 2160} {
		p := plan(t, e, c, Request{Play: wire.PlayRequest{Delivery: wire.DeliveryTranscode, Transcode: &wire.TranscodeTargets{MaxHeight: asked}}})
		o := p.Order()
		if o.Video.MaxHeight != 1920 || o.Video.MaxBitrate != 16_000_000 {
			t.Errorf("asked %d: height %d, bitrate %d; want 1920, 16000000", asked, o.Video.MaxHeight, o.Video.MaxBitrate)
		}
		if h := outHeight(o.Video, c.Facts.Video); h != 1920 || outWidth(c.Facts.Video, h) != 1080 {
			t.Errorf("asked %d: made %dx%d, want 1080x1920", asked, outWidth(c.Facts.Video, h), h)
		}
	}
}
