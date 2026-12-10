package delivery

import (
	"context"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/files"
)

// A transcode asked with both streams copied answers method transcode,
// as wire.Serve (and the engine, which refuses another) has it; it takes
// no transcode slot.
func TestTranscodeCopiedIsATranscode(t *testing.T) {
	m := &fakeMaker{enc: allEncoders}
	e := &Executor{Maker: m, Path: func(context.Context, string, string) (string, error) { return "", nil },
		Libraries:   func(context.Context) (files.Libraries, error) { return files.Libraries{}, nil },
		Fingerprint: func(context.Context, string, string, *files.File) (string, error) { return "", nil }}
	c := sdrCopy()
	req := wire.PlayRequest{Delivery: wire.DeliveryTranscode,
		Transcode: &wire.TranscodeTargets{VideoCodec: wire.CodecCopy, AudioCodec: wire.CodecCopy}}
	served, err := wire.Serve(req, c.Facts, "a1", 0, allEncoders.Wire())
	if err != nil || served.Method != wire.MethodTranscode {
		t.Fatalf("wire.Serve: %+v %v", served, err)
	}
	p := plan(t, e, c, Request{Play: req})
	if p.VideoConverted {
		t.Error("counted as converting the video")
	}
	if p.Method() != wire.MethodTranscode {
		t.Errorf("delivery transcode (copy/copy) answered method %q, MSFP wants %q (engine refuses: \"another method than the delivery asked\")",
			p.Method(), wire.MethodTranscode)
	}
}
