package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
)

// serve answers one connection with lines, by the client's command
// ("" for the greeting).
func serve(t *testing.T, answer func(cmd string) string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.Write([]byte(answer("") + "\r\n"))
		r := bufio.NewReader(c)
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			c.Write([]byte(answer(strings.TrimSpace(l)) + "\r\n"))
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// Mail errors are worded by kind, never with what the server said: a
// service that isn't SMTP (its first line could be anything), a refusal
// for now, a domain that's an address.
func TestMailErrorsWordedByKind(t *testing.T) {
	ctx := context.Background()
	port := serve(t, func(string) string { return "HTTP/1.1 400 secret bob@example.org" })
	s := &Sender{Host: "127.0.0.1", Port: port, TLS: "none", From: "noreply@example.org"}
	err := s.Send(ctx, "ann@example.org", "Hi", "Hello")
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "bob") || !strings.Contains(err.Error(), "didn't answer as an SMTP server") {
		t.Errorf("not SMTP: %v", err)
	}

	port = serve(t, func(cmd string) string {
		switch {
		case cmd == "":
			return "220 hi"
		case strings.HasPrefix(cmd, "RCPT"):
			return "452 4.2.2 ann@example.org: mailbox full"
		case strings.HasPrefix(cmd, "QUIT"):
			return "221 bye"
		}
		return "250 ok"
	})
	s.Port = port
	err = s.Send(ctx, "ann@example.org", "Hi", "Hello")
	if err == nil || strings.Contains(err.Error(), "ann") || Reason(err) != "the SMTP server refused the recipient for now (452)" {
		t.Errorf("for now: %v", err)
	}

	if err := s.Send(ctx, "a@[127.0.0.1]", "Hi", "Hello"); err != ErrAddress {
		t.Errorf("an address literal: %v", err)
	}
}
