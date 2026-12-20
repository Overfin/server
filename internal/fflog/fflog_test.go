package fflog

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// The tail keeps the end only: a line cut by the bytes dropped is left
// out, as are empty and repeated ones, and only the last TailLines.
func TestTail(t *testing.T) {
	var tail Tail
	tail.Write([]byte(strings.Repeat("x", TailBytes) + "\nfirst\n\n"))
	tail.Write([]byte("same\nsame\r\nlast"))
	if got := tail.String(); got != "first | same | last" {
		t.Fatalf("got %q", got)
	}
	var many Tail
	for i := range 50 {
		many.Write([]byte("line " + strconv.Itoa(i) + "\n"))
	}
	got := strings.Split(many.String(), " | ")
	if len(got) != TailLines || got[0] != "line 30" || got[len(got)-1] != "line 49" {
		t.Fatalf("%d lines, last %q", len(got), got[len(got)-1])
	}
	if len(many.buf) > TailBytes {
		t.Fatalf("kept %d bytes", len(many.buf))
	}
}

// Nothing that could carry a secret is left in a line: URLs without
// their user, password, query or fragment, other query strings,
// credentials, values named as secrets, long opaque runs, the command
// line's echo; nor control characters.
func TestRedact(t *testing.T) {
	secrets := []string{"s3cret", "hunter2", "TICKETVALUE", "abc.def.ghi", "c00kie", "0123456789abcdef0123456789abcdef", "4711", "frag"}
	for _, c := range []struct{ in, want string }{
		{"[aost#0:1 @ 0x55d0c0ffee00] Unknown encoder 'libfdk_aac'", "[aost#0:1] Unknown encoder 'libfdk_aac'"},
		{"[https @ 0x1] Opening 'https://bob:s3cret@peer.example:8443/media/f.mkv?ticket=TICKETVALUE#frag' for reading",
			"[https] Opening 'https://peer.example:8443/media/f.mkv' for reading"},
		{"Error opening input file seg.ts?token=TICKETVALUE.", "Error opening input file seg.ts"},
		{"HTTP header: Authorization: Bearer abc.def.ghi", "HTTP header: Authorization: [redacted]"},
		{"Cookie: session=c00kie; other=c00kie", "Cookie: [redacted]"},
		{"Opening with the bearer abc.def.ghi", "Opening with the bearer [redacted]"},
		{"headers='X-Api-Token: c00kie'", "headers='X-Api-Token: [redacted]"},
		{"password=hunter2 pin: 4711", "password=[redacted] pin: [redacted]"},
		{"Invalid data in /cache/deliveries/0123456789abcdef0123456789abcdef/s3.ts", "Invalid data in /cache/deliveries/[redacted]/s3.ts"},
		{"Splitting the commandline.", ""},
		{"Command line:", ""},
		{"ffmpeg -i https://peer.example/x?ticket=TICKETVALUE out.ts", ""},
		{"bell\a and\x1b[31m escape", "bell and[31m escape"},
		{"-force_key_frames:0 expr:gte(t,n_forced*6) keyframe", "-force_key_frames:0 expr:gte(t,n_forced*6) keyframe"},
	} {
		got := Redact(c.in)
		if got != c.want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
		for _, s := range secrets {
			if strings.Contains(got, s) {
				t.Errorf("Redact(%q) kept %q", c.in, s)
			}
		}
	}
	if got := Redact(strings.Repeat("é", 400)); len(got) > lineMax+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("a long line: %d bytes", len(got))
	}
}

func TestStatus(t *testing.T) {
	err := exec.Command("sh", "-c", "exit 8").Run()
	if got := Status(err); got != "exit status 8" {
		t.Errorf("got %q", got)
	}
	if got := Status(errors.New("exec: /path/x: no such file")); got != "not started or not waited for" {
		t.Errorf("got %q", got)
	}
}
