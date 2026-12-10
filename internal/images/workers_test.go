package images

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary is its own image worker, as the backend's program is:
// started again with workerEnv set. workerTestEnv (in the pool's env)
// makes it misbehave.
const workerTestEnv = "OVERFIN_IMAGE_WORKER_TEST"

func TestMain(m *testing.M) {
	if os.Getenv(workerEnv) != "" {
		switch os.Getenv(workerTestEnv) {
		case "crash":
			readRequest(os.Stdin)
			os.Exit(3)
		case "hang":
			readRequest(os.Stdin)
			time.Sleep(time.Hour)
		case "eat":
			// Past its memory cap: it must fail, not grow. Surviving, it
			// answers an image 12345 pixels wide.
			capMemory()
			readRequest(os.Stdin)
			b := make([]byte, 2<<30)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			writeAnswer(os.Stdout, statusMade, 12345, [][]byte{b[:1]})
			os.Exit(0)
		case "short":
			// Made, but one image short of the widths asked.
			for {
				widths, _, _, err := readRequest(os.Stdin)
				if err != nil {
					os.Exit(0)
				}
				writeAnswer(os.Stdout, statusMade, 10, make([][]byte, len(widths)-1))
			}
		case "env":
			// Its environment, as its one image.
			readRequest(os.Stdin)
			env := []byte(strings.Join(os.Environ(), "\n"))
			writeAnswer(os.Stdout, statusMade, 10, [][]byte{env})
			os.Exit(0)
		}
		RunWorker()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testPicture(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestWorkersMakeImages(t *testing.T) {
	p, err := Workers(2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	raw := testPicture(t, 800, 400)
	outs, width, err := p.Transform(raw, []int{200, 0}, "image/jpeg")
	if err != nil || width != 800 || len(outs) != 2 {
		t.Fatalf("%d outputs, width %d, %v", len(outs), width, err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(outs[0]))
	if err != nil || format != "jpeg" || cfg.Width != 200 {
		t.Errorf("first: %s %dpx %v", format, cfg.Width, err)
	}
	want, _, _ := InProcess(raw, []int{200, 0}, "image/jpeg")
	if !bytes.Equal(outs[1], want[1]) {
		t.Error("a worker's image isn't what the backend would make")
	}
	// Not an image Overfin takes: refused, and the worker goes on.
	if _, _, err := p.Transform([]byte("<svg/>"), []int{0}, "image/png"); !errors.Is(err, ErrUnsafe) {
		t.Errorf("an SVG: %v", err)
	}
	if _, _, err := p.Transform(raw, []int{100}, "image/png"); err != nil {
		t.Errorf("after a refusal: %v", err)
	}
}

// A worker that dies, or takes too long, is replaced; its image is refused.
func TestWorkersFail(t *testing.T) {
	p, err := Workers(1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	raw := testPicture(t, 10, 10)

	p.env = []string{workerTestEnv + "=crash"}
	if _, _, err := p.Transform(raw, []int{0}, "image/png"); !errors.Is(err, ErrUnsafe) {
		t.Errorf("a crashed worker: %v", err)
	}
	p.env = []string{workerTestEnv + "=hang"}
	p.timeout = 500 * time.Millisecond
	start := time.Now()
	if _, _, err := p.Transform(raw, []int{0}, "image/png"); !errors.Is(err, ErrUnsafe) || time.Since(start) > 5*time.Second {
		t.Errorf("a hung worker: %v after %v", err, time.Since(start))
	}
	if !raceBuild {
		p.env = []string{workerTestEnv + "=eat"}
		p.timeout = 20 * time.Second
		if _, _, err := p.Transform(raw, []int{0}, "image/png"); !errors.Is(err, ErrUnsafe) {
			t.Errorf("a worker past its memory: %v", err)
		}
	}
	p.env = nil
	p.timeout = workerTimeout
	if _, _, err := p.Transform(raw, []int{0}, "image/png"); err != nil {
		t.Errorf("a new worker after both: %v", err)
	}
}

// A worker's answer must be one image per width asked: one short is the
// worker's failure, never an index past the end for the caller.
func TestWorkerShortAnswer(t *testing.T) {
	p, err := Workers(1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.env = []string{workerTestEnv + "=short"}
	if outs, _, err := p.Transform(testPicture(t, 10, 10), []int{0, 5}, "image/png"); !errors.Is(err, ErrUnsafe) {
		t.Errorf("one image for two widths: %d images, %v", len(outs), err)
	}
}

// A worker gets none of the backend's environment (its keys, tokens).
func TestWorkerEnvironment(t *testing.T) {
	t.Setenv("OVERFIN_SECRET_KEY", "not-for-workers")
	p, err := Workers(1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.env = []string{workerTestEnv + "=env"}
	outs, _, err := p.Transform(testPicture(t, 10, 10), []int{0}, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Split(string(outs[0]), "\n")
	slices.Sort(env)
	if want := []string{workerEnv + "=1", workerTestEnv + "=env"}; !slices.Equal(env, want) {
		// Not printed: it would be the whole environment of the test.
		t.Errorf("a worker's environment has %d variables, want only %q", len(env), want)
	}
}

// An answer is held to maxRaw in all, not each of its images.
func TestWorkerAnswerBounded(t *testing.T) {
	var b bytes.Buffer
	half := make([]byte, maxRaw/2+1)
	writeAnswer(&b, statusMade, 10, [][]byte{half, half})
	if _, _, err := readAnswer(&b); err == nil {
		t.Error("an answer past maxRaw in all was read")
	}
}

// A worker that died while idle (killed: by the kernel short of memory,
// say) doesn't get the next image refused, for days, as the image's fault:
// a new worker takes it.
func TestIdleWorkerDeadImageNotRefused(t *testing.T) {
	p, err := Workers(1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	raw := testPicture(t, 20, 20)
	if _, _, err := p.Transform(raw, []int{0}, "image/png"); err != nil {
		t.Fatal(err)
	}
	w := <-p.idle
	w.cmd.Process.Signal(syscall.SIGKILL)
	w.cmd.Wait()
	p.idle <- w
	if _, _, err := p.Transform(raw, []int{0}, "image/png"); err != nil {
		t.Errorf("a good image after the idle worker died: %v", err)
	}
}
