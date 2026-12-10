package mail

import (
	"bufio"
	"context"
	"mime"
	"net"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

// A long subject of accented letters and emoji is folded: no header line
// over 998 bytes, and it reads back whole.
func TestLongSubjectFolded(t *testing.T) {
	from := &netmail.Address{Name: "Site\r\nBcc: x@evil.com", Address: "a@b.example"}
	to := &netmail.Address{Address: "c@d.example"}
	subj := strings.Repeat("é", 40) + " " + strings.Repeat("😀", 80) + " has an account on " + strings.Repeat("ü", 40)
	b, err := message(from, to, Message{Subject: subj, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\r\n") {
		if len(l) > 998 {
			t.Errorf("line of %d bytes: %.60s...", len(l), l)
		}
		if strings.HasPrefix(l, "Bcc:") {
			t.Errorf("injected: %q", l)
		}
	}
	msg, err := netmail.ReadMessage(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject")); err != nil || got != subj {
		t.Errorf("read back: %q %v", got, err)
	}
}

// quietSMTP is an SMTP server that accepts one message, hanging up
// after it when hangUp, without answering QUIT.
func quietSMTP(t *testing.T, ehlo []string, hangUp bool) (string, int, chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 100)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		w := func(s string) { c.Write([]byte(s + "\r\n")) }
		w("220 hi")
		data := false
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			l = strings.TrimRight(l, "\r\n")
			if data {
				if l == "." {
					data = false
					w("250 queued")
					if hangUp {
						return
					}
				}
				continue
			}
			got <- l
			switch {
			case strings.HasPrefix(l, "EHLO"):
				for i, e := range ehlo {
					if i == len(ehlo)-1 {
						w("250 " + e)
					} else {
						w("250-" + e)
					}
				}
			case strings.HasPrefix(l, "STARTTLS"):
				w("454 no tls")
			case strings.HasPrefix(l, "DATA"):
				w("354 go")
				data = true
			case strings.HasPrefix(l, "QUIT"):
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port, got
}

// A message the server accepted was sent, though it hangs up before QUIT.
func TestSentThoughNoQuit(t *testing.T) {
	h, p, _ := quietSMTP(t, []string{"hi"}, true)
	s := &Sender{Host: h, Port: p, TLS: "none", From: "a@b.example", Timeout: 5 * time.Second}
	err := s.Send(context.Background(), "c@d.example", "s", "body")
	if err != nil {
		t.Errorf("accepted, but: %v", err)
	}
}
