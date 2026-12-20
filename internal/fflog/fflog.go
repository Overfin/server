// Package fflog keeps what an ffmpeg run said on its standard error, its
// last few KB, for the log line written when the run fails: redacted
// first (SECURITY.md rule 54), as ffmpeg may echo its input's and
// output's names, URLs, headers and its command line.
package fflog

import (
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

// TailBytes is how much of the end of ffmpeg's standard error a Tail
// keeps, and TailLines how many of its lines are logged at most.
const (
	TailBytes = 4 << 10
	TailLines = 20
	// lineMax is a line's length at most, the rest cut.
	lineMax = 300
)

// Tail is an ffmpeg run's standard error: its last TailBytes, the rest
// dropped as it comes.
type Tail struct {
	mu   sync.Mutex
	buf  []byte
	lost bool // bytes before buf were dropped
}

// Write keeps the end of what was written.
func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - TailBytes; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.lost = true
	}
	return len(p), nil
}

// String is the tail's last TailLines lines, redacted, joined by " | ":
// a line cut by the bytes dropped before it is left out, as are empty
// ones and one repeating the line before.
func (t *Tail) String() string {
	t.mu.Lock()
	text := string(t.buf)
	lost := t.lost
	t.mu.Unlock()
	if lost {
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		} else {
			text = ""
		}
	}
	var lines []string
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = Redact(line)
		if line == "" || len(lines) > 0 && lines[len(lines)-1] == line {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > TailLines {
		lines = lines[len(lines)-TailLines:]
	}
	return strings.Join(lines, " | ")
}

// Status is how a run ended, from cmd.Wait's error: "exit status 1",
// "signal: killed", else "not started or not waited for".
func Status(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.Error()
	}
	if err == nil {
		return "exit status 0"
	}
	return "not started or not waited for"
}

var (
	// pointer is ffmpeg's "@ 0x55d0c0ffee00" in "[aac @ 0x…]".
	pointer = regexp.MustCompile(`\s*@\s*0x[0-9a-fA-F]+`)
	// anyURL is a URL of any scheme, up to a space or a quote.
	anyURL = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s'"<>]*`)
	// query is a query string after anything else (a file's name).
	query = regexp.MustCompile(`([^\s'"?])\?[^\s'"]+`)
	// header is a header carrying credentials, its whole value to the
	// line's end (cookies are several).
	header = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie)(\s*:\s*).*$`)
	// scheme is a header's credentials.
	scheme = regexp.MustCompile(`(?i)\b(bearer|basic|digest)\s+[^\s'"]+`)
	// named is a value named as a secret: "token=…", "Cookie: …".
	named = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-[a-z0-9-]*(?:token|key|auth)|access_token|token|ticket|password|passwd|pass|pin|secret|api[_-]?key|apikey|key|sig|signature|session|auth|credential|credentials)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	// opaque is a long run of letters and digits without a separator, as
	// tokens, tickets and keys are.
	opaque = regexp.MustCompile(`[A-Za-z0-9_+=-]{32,}`)
)

// echoes are the starts of the lines in which ffmpeg repeats its command
// line and options (-loglevel debug, -report): dropped whole.
var echoes = []string{"Splitting the commandline", "Reading option", "Command line:", "Applying option",
	"Successfully parsed", "Finished splitting", "Parsing a group", "Optional parameters", "ffmpeg ", "ffprobe "}

// Redact is one line of ffmpeg's with nothing in it that could carry a
// secret: a URL without its user, password, query or fragment; any other
// query string dropped; credentials, values named as a secret and long
// opaque runs replaced by "[redacted]"; a line echoing the command line
// dropped (""); no control characters, its pointers left out, its length
// cut at lineMax.
func Redact(line string) string {
	line = strings.ToValidUTF8(line, "?")
	line = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return -1
		}
		return r
	}, line)
	line = strings.TrimSpace(pointer.ReplaceAllString(line, ""))
	for _, e := range echoes {
		if strings.HasPrefix(line, e) {
			return ""
		}
	}
	line = anyURL.ReplaceAllStringFunc(line, func(u string) string {
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		rest := u[strings.Index(u, "://")+3:]
		host := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			host = rest[:i]
		}
		if i := strings.LastIndexByte(host, '@'); i >= 0 {
			u = u[:len(u)-len(rest)] + rest[i+1:]
		}
		return u
	})
	line = query.ReplaceAllString(line, "$1")
	line = header.ReplaceAllString(line, "$1$2[redacted]")
	line = scheme.ReplaceAllString(line, "$1 [redacted]")
	line = named.ReplaceAllString(line, "$1$2[redacted]")
	line = opaque.ReplaceAllString(line, "[redacted]")
	if len(line) > lineMax {
		cut := lineMax
		for cut > 0 && !utf8Start(line[cut]) {
			cut--
		}
		line = line[:cut] + "…"
	}
	return line
}

func utf8Start(b byte) bool { return b&0xc0 != 0x80 }
