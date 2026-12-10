package previews

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/msfp-io/msfp-go/describe"
)

// FrameMaxWidth is the widest frame Frame gives; narrower videos keep
// their width.
const FrameMaxWidth = 1920

// FrameMaxBytes is the most a frame may weigh, as a JPEG.
const FrameMaxBytes = 10 << 20

// FrameTimeLimit is how long taking one frame may take.
var FrameTimeLimit = 30 * time.Second

// ErrNoFrame is a moment the video has no frame at (past its end), or a
// file ffmpeg couldn't take one from.
var ErrNoFrame = errors.New("previews: no frame there")

// frameArguments are ffmpeg's arguments for one frame of the file open as
// its descriptor 3, read as demuxer (its sniffed type: a file that's
// really a playlist or a concat list can't make ffmpeg read another, rules
// 78 and 141, as previews and marks do): seek to at (a seek, then the frames up to it
// decoded), the first video stream that isn't a cover picture, one frame,
// tone mapped to standard range when hdr (with Jellyfin's ffmpeg's own
// tone mapping, as its conversions do, or the picture looks grey and
// washed out), at most FrameMaxWidth wide, as a JPEG on the standard
// output.
func frameArguments(at float64, hdr bool, demuxer string) []string {
	filter := "scale=w=min(" + strconv.Itoa(FrameMaxWidth) + "\\,iw):h=-2"
	if hdr {
		filter = "tonemapx=tonemap=bt2390:transfer=bt709:matrix=bt709:primaries=bt709:range=tv:format=yuv420p," + filter
	}
	return []string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-ss", strconv.FormatFloat(at, 'f', 3, 64),
		// The file only, nothing it names; the one Overfin opened and
		// checked, never a path ffmpeg would resolve again.
		"-protocol_whitelist", "file", "-f", demuxer, "-i", "file:/proc/self/fd/3",
		"-map", "0:V:0", "-frames:v", "1", "-vf", filter,
		"-q:v", "3", "-f", "mjpeg", "pipe:1"}
}

// Frame takes one frame of a video file (open, a library's) at a moment
// (seconds), with ffmpeg, at the lowest priority, within FrameTimeLimit
// and FrameMaxBytes: a JPEG at most FrameMaxWidth wide, tone mapped when
// hdr. ErrNoFrame when there's none there.
func Frame(ctx context.Context, ffmpeg string, file *os.File, at float64, hdr bool) ([]byte, error) {
	if math.IsNaN(at) || math.IsInf(at, 0) || at < 0 || at > 2*24*3600 {
		return nil, ErrNoFrame
	}
	head := make([]byte, describe.SniffSize)
	n, _ := file.ReadAt(head, 0)
	demuxer := describe.Demuxer(describe.Sniff(head[:n]))
	if demuxer == "" {
		return nil, ErrNoFrame // not a video file
	}
	ctx, cancel := context.WithTimeout(ctx, FrameTimeLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, frameArguments(at, hdr, demuxer)...)
	cmd.ExtraFiles = []*os.File{file}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 19) // the lowest
	body, readErr := io.ReadAll(io.LimitReader(out, FrameMaxBytes+1))
	if len(body) > FrameMaxBytes {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, ErrNoFrame
	}
	err = cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case readErr != nil || err != nil || len(body) == 0:
		return nil, ErrNoFrame
	}
	return body, nil
}
