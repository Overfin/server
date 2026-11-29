package api_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/api"
)

// The server's bitrate cap as it is now (limits.max_bitrate_kbps lowered
// since the engine opened, which kept the old one) holds for paired
// servers too: a file above it is refused, as the engine would refuse it;
// the same file plays with no cap.
func TestPeerHostCurrentBitrateCap(t *testing.T) {
	ctx := context.Background()
	x := pairForPlay(t)
	films := fmt.Sprintf("%032x", 0xf1)
	// Heat's file (10,000 bytes) said to last 10 ms: 8,000 kbps.
	c, ok, err := x.stB.CopyByHandle(ctx, heatCopy, []string{films})
	if err != nil || !ok {
		t.Fatalf("Heat's copy: %v %v", ok, err)
	}
	c.Facts.DurationMs = 10
	if err := x.stB.PutCopy(ctx, c); err != nil {
		t.Fatal(err)
	}
	req := msfp.StartRequest{Peer: msfp.PeerRef{ID: x.aOnB.ID, Name: "A", Libraries: []string{films}}, Copy: heatCopy,
		Title: "movie/tmdb/949", Purpose: wire.PurposePlay, Delivery: wire.DeliveryFile, MediaType: "video/matroska"}
	start := func(kbps int) error {
		pb := x.pbB
		pb.MaxBitrateKbps = kbps
		host := api.PeerHost{Current: func() (api.Playback, bool) { return pb, true }}
		_, err := host.Start(ctx, req)
		return err
	}
	if err := start(1000); !errors.Is(err, msfp.ErrDeliveryRefused) {
		t.Errorf("a file above the server's current cap: %v", err)
	}
	if err := start(0); err != nil {
		t.Errorf("the same file with no cap: %v", err)
	}
}
