package overfin

import (
	"testing"

	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/gpu"
)

// NVIDIA converts by CUDA; Intel and AMD by VA-API at their render
// device, Intel tone mapping; a GPU with no encoder, no device, or of
// another family leaves it to the processor.
func TestHardwareOf(t *testing.T) {
	find := func(id string) gpu.Family {
		f, ok := gpu.Find(id)
		if !ok {
			t.Fatalf("no family %s", id)
		}
		return f
	}
	if hw := hardwareOf(find("nvidia-ada"), ""); hw.API != delivery.CUDA || len(hw.Encodes) == 0 {
		t.Errorf("NVIDIA: %+v", hw)
	}
	if hw := hardwareOf(find("intel-tigerlake"), "/dev/dri/renderD128"); hw.API != delivery.VAAPI || hw.Render != "/dev/dri/renderD128" ||
		!hw.ToneMaps || len(hw.Decodes) == 0 || len(hw.Encodes) == 0 {
		t.Errorf("Intel: %+v", hw)
	}
	if hw := hardwareOf(find("amd-vcn3"), "/dev/dri/renderD129"); hw.API != delivery.VAAPI || hw.ToneMaps {
		t.Errorf("AMD: %+v", hw)
	}
	for _, c := range []struct{ id, device string }{
		{"amd-navi24", "/dev/dri/renderD128"}, {"intel-arc", ""}, {"intel-arc", "/dev/null"},
		{"rockchip-rk3588", ""}, {gpu.Software, ""},
	} {
		if hw := hardwareOf(find(c.id), c.device); hw.API != "" {
			t.Errorf("%s %q: %+v", c.id, c.device, hw)
		}
	}
}
