package subtitles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
	"unicode/utf8"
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
// else the video file's stream index. charset: a text file's character
// set when it isn't UTF-8 ("" otherwise).
func ffmpegArguments(external bool, index int, from, to float64, pictures, matroska bool, charset string) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-copyts"}
	if !matroska {
		args = append(args, "-start_at_zero")
	}
	args = append(args, "-ss", seconds(from))
	if external && !pictures && charset != "" {
		args = append(args, "-sub_charenc", charset)
	}
	stream := "0:s:0"
	if !external {
		stream = "0:" + strconv.Itoa(index)
	}
	// Only the file itself: a "subtitle" that is really a playlist
	// (#EXTM3U naming http:// segments) would have ffmpeg fetch them. The
	// file is the one Overfin opened and checked, passed as a descriptor:
	// never a path ffmpeg would resolve again.
	args = append(args, "-protocol_whitelist", "file", "-i", "file:/proc/self/fd/3", "-map", stream, "-to", seconds(to))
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
// max bytes. Its own messages are dropped. ctx carries the time limit.
func runFFmpeg(ctx context.Context, ffmpeg string, args []string, file *os.File, max int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.ExtraFiles = []*os.File{file}
	cmd.WaitDelay = 2 * time.Second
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
	case readErr != nil || err != nil:
		return nil, ErrFailed
	}
	return body, nil
}

// textCharset is the character set ffmpeg is told a subtitle file is in:
// none when it reads as UTF-8 (or starts with a byte order mark, which
// ffmpeg reads), else Windows-1252, the usual one of the others (French
// .srt files often are). Five bytes aren't Windows-1252's characters, and
// ffmpeg drops a line holding one: a file with them (another code page's,
// Windows-1250's ť, say) is read as ISO-8859-1, whose every byte is a
// character, so no line is dropped. Its start is enough to tell.
func textCharset(f io.ReaderAt) string {
	buf := make([]byte, 256<<10)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	b := buf[:n]
	if bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) || bytes.HasPrefix(b, []byte{0xFF, 0xFE}) || bytes.HasPrefix(b, []byte{0xFE, 0xFF}) {
		return ""
	}
	// A character cut at the end of what was read isn't an error.
	if n == len(buf) {
		for i := 1; i < utf8.UTFMax && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if utf8.Valid(b) {
		return ""
	}
	for _, c := range []byte{0x81, 0x8d, 0x8f, 0x90, 0x9d} {
		if bytes.IndexByte(b, c) >= 0 {
			return "ISO-8859-1"
		}
	}
	return "CP1252"
}
