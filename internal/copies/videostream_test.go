package copies

import (
	"testing"

	"github.com/msfp-io/msfp-go/describe"

	"github.com/overfin/server/internal/media"
)

// A first video stream without a size (broken, undecodable) before the
// real one: "v" is the stream the copy's facts describe, the second.
func TestVideoStreamIsTheOneDescribed(t *testing.T) {
	js := `{"streams":[{"index":0,"codec_type":"video","codec_name":"mjpeg","width":0,"height":0},
{"index":1,"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"pix_fmt":"yuv420p"},
{"index":2,"codec_type":"audio","codec_name":"aac","channels":2}],"format":{"duration":"60.0","nb_streams":3}}`
	pr, err := describe.Parse("video/x-matroska", 1000, describe.Outputs{Streams: []byte(js)})
	if err != nil {
		t.Fatal(err)
	}
	c, streams, _ := Shape(pr, media.VideoFile{})
	if c.Video == nil || c.Video.Width != 1920 {
		t.Fatalf("video: %+v", c.Video)
	}
	if got, ok := streams["v"]; !ok || got != 1 {
		t.Errorf(`"v" is ffprobe's stream %d (%v), want 1: %v`, got, ok, streams)
	}
}
