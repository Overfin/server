package subtitles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/overfin/server/internal/fflog"
	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// ffmpegArguments are ffmpeg's arguments for a stretch of the file open as
// its descriptor 3: read from `from` (a seek, not a read of the whole
// file), keep the file's own times, take one stream, stop writing at `to`,
// write it to the standard output.
//
// Times count from the file's start (-start_at_zero), as the player's do:
// a file whose own times start later (TS recordings, often minutes in)
// would otherwise give empty or shifted stretches. Not for Matroska: its
// own reader keeps the file's times, and this way stands in for it when
// it can't read one, so both must agree. The end is the output's: as the
// input's (-t or -to before -i), some files are read to their end.
//
// external: the track is a file of its own, its first subtitle stream;
// else the video file's stream index; a text file is UTF-8 (recoded).
// demuxer: what ffmpeg reads the file as.
func ffmpegArguments(external bool, index int, from, to float64, pictures, matroska bool, demuxer string) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-copyts"}
	if !matroska {
		args = append(args, "-start_at_zero")
	}
	args = append(args, "-ss", seconds(from))
	stream := "0:s:0"
	if !external {
		stream = "0:" + strconv.Itoa(index)
	}
	// Only the file itself: a "subtitle" that is really a playlist
	// (#EXTM3U naming http:// segments) would have ffmpeg fetch them. The
	// file is the one Overfin opened and checked, passed as a descriptor:
	// never a path ffmpeg would resolve again.
	args = append(args, "-protocol_whitelist", "file", "-f", demuxer, "-i", "file:/proc/self/fd/3", "-map", stream, "-to", seconds(to))
	if pictures {
		args = append(args, "-c:s", "copy", "-f", "sup")
	} else {
		args = append(args, "-c:s", "webvtt", "-f", "webvtt")
	}
	return append(args, "pipe:1")
}

func seconds(s float64) string { return strconv.FormatFloat(s, 'f', 3, 64) }

// Why a run of ffmpeg gave nothing.
var (
	// ErrTooSlow is a stretch that took longer than its time limit.
	ErrTooSlow = errors.New("subtitles: too slow")
	// ErrTooLarge is a stretch larger than its limit.
	ErrTooLarge = errors.New("subtitles: too large")
	// ErrFailed is a stretch ffmpeg couldn't read.
	ErrFailed = errors.New("subtitles: ffmpeg failed")
)

// runFFmpeg runs ffmpeg with fixed arguments, no shell, the file as its
// descriptor 3, and gives what it wrote to its standard output, at most
// max bytes. A run that failed is ErrFailed with how it ended and the end
// of its messages, redacted (fflog), for the log. ctx carries the time
// limit.
func runFFmpeg(ctx context.Context, ffmpeg string, args []string, file *os.File, max int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.ExtraFiles = []*os.File{file}
	cmd.WaitDelay = 2 * time.Second
	stderr := &fflog.Tail{}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrFailed
	}
	if err := cmd.Start(); err != nil {
		return nil, ErrFailed
	}
	body, readErr := io.ReadAll(io.LimitReader(out, int64(max)+1))
	if len(body) > max {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, ErrTooLarge
	}
	err = cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %s", ErrFailed, fflog.Status(err), stderr.String())
	case readErr != nil:
		return nil, ErrFailed
	}
	return body, nil
}

// maxRecoded is the largest subtitle file decoded to UTF-8 here; one
// already in UTF-8 is handed to ffmpeg as it is, at any size.
const maxRecoded = 32 << 20

// textEncoding is what a text subtitle file is decoded from, to hand
// ffmpeg UTF-8: nil when it already is UTF-8 or starts with a byte order
// mark (ffmpeg reads those). UTF-16 without a mark when its start reads as
// one (half its bytes zero, on one side: subtitles are mostly digits and
// Latin letters); it's valid UTF-8 too, so it's told first. Else
// Windows-1252, the usual one of the others (French .srt files often
// are). Go decodes it, not ffmpeg: ffmpeg drops every line holding one of
// the five bytes Windows-1252 lacks (0x81, 0x8D, 0x8F, 0x90, 0x9D), which
// a file in another code page has (Windows-1250's ť, 1251's ђ); here they
// become U+FFFD and the line stays. Its start is enough to
// tell.
func textEncoding(f io.ReaderAt) encoding.Encoding {
	buf := make([]byte, 256<<10)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	b := buf[:n]
	if bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) || bytes.HasPrefix(b, []byte{0xFF, 0xFE}) || bytes.HasPrefix(b, []byte{0xFE, 0xFF}) {
		return nil
	}
	if order, ok := utf16Order(b); ok {
		return unicode.UTF16(order, unicode.IgnoreBOM)
	}
	// A character cut at the end of what was read isn't an error.
	if n == len(buf) {
		for i := 1; i < utf8.UTFMax && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if utf8.Valid(b) {
		return nil
	}
	return charmap.Windows1252
}

// utf16Order says whether text without a byte order mark is UTF-16, and
// in which order: of its first pairs of bytes, at least 40% have a zero
// on one side and under 5% on the other.
func utf16Order(b []byte) (unicode.Endianness, bool) {
	b = b[:min(len(b), 4096)&^1]
	pairs := len(b) / 2
	if pairs < 8 {
		return unicode.LittleEndian, false
	}
	first, second := 0, 0
	for i := 0; i < len(b); i += 2 {
		if b[i] == 0 {
			first++
		}
		if b[i+1] == 0 {
			second++
		}
	}
	switch {
	case first*10 >= pairs*4 && second*20 < pairs:
		return unicode.BigEndian, true
	case second*10 >= pairs*4 && first*20 < pairs:
		return unicode.LittleEndian, true
	}
	return unicode.LittleEndian, false
}

// recoded is the file decoded from enc to UTF-8, in memory (a memfd,
// handed to ffmpeg as the file would be). The caller closes it.
func recoded(file io.ReaderAt, size int64, enc encoding.Encoding) (*os.File, error) {
	if size > maxRecoded {
		return nil, ErrTooLarge
	}
	fd, err := unix.MemfdCreate("subtitle", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, ErrFailed
	}
	out := os.NewFile(uintptr(fd), "subtitle")
	if _, err := io.Copy(out, enc.NewDecoder().Reader(io.NewSectionReader(file, 0, size))); err != nil {
		out.Close()
		return nil, ErrFailed
	}
	return out, nil
}
