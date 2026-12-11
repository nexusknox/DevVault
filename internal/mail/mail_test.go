package mail

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/quotedprintable"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestBuild(t *testing.T) {
	msg, err := build("DevVault <noreply@devvault.example>", Message{
		To: "jane@example.com", Subject: "Join Ünïcode Labs", Body: "Hello\nVisit https://devvault.example/invitations/abc=def\n",
	}, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(msg)))
	h, err := r.ReadMIMEHeader()
	if err != nil {
		t.Fatal(err)
	}
	if h.Get("To") != "jane@example.com" || !strings.HasPrefix(h.Get("Subject"), "=?utf-8?q?") ||
		!strings.HasSuffix(h.Get("Message-Id"), "@devvault.example>") {
		t.Errorf("headers: %v", h)
	}
	body, _ := io.ReadAll(quotedprintable.NewReader(r.R))
	if string(body) != "Hello\r\nVisit https://devvault.example/invitations/abc=def\r\n" {
		t.Errorf("body = %q", body)
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	for _, m := range []Message{
		{To: "a@example.com\r\nBcc: victim@example.com", Subject: "x"},
		{To: "a@example.com", Subject: "x\nBcc: victim@example.com"},
	} {
		if _, err := build("noreply@example.com", m, time.Now()); !errors.Is(err, ErrHeaderInjection) {
			t.Errorf("expected ErrHeaderInjection for %+v, got %v", m, err)
		}
	}
}

// fakeSMTP accepts one message and returns the DATA payload.
func fakeSMTP(t *testing.T) (port int, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		tp := textproto.NewConn(conn)
		tp.PrintfLine("220 fake ESMTP")
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			switch cmd := strings.ToUpper(strings.SplitN(line, " ", 2)[0]); cmd {
			case "EHLO", "HELO":
				tp.PrintfLine("250 fake")
			case "MAIL", "RCPT":
				tp.PrintfLine("250 ok")
			case "DATA":
				tp.PrintfLine("354 go ahead")
				data, _ := io.ReadAll(tp.DotReader())
				ch <- string(data)
				tp.PrintfLine("250 queued")
			case "QUIT":
				tp.PrintfLine("221 bye")
				return
			default:
				tp.PrintfLine("502 unsupported")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ch
}

func TestSMTPSender(t *testing.T) {
	port, got := fakeSMTP(t)
	s := &SMTPSender{Host: "127.0.0.1", Port: port, From: "noreply@devvault.example", Timeout: 5 * time.Second}
	if err := s.Send(context.Background(), Message{To: "jane@example.com", Subject: "Hi", Body: "Welcome"}); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-got:
		if !strings.Contains(data, "To: jane@example.com") || !strings.Contains(data, "Welcome") {
			t.Errorf("unexpected message: %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message received")
	}
}

func TestSMTPSenderConnectionFailure(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	s := &SMTPSender{Host: "127.0.0.1", Port: port, From: "noreply@devvault.example", Timeout: 2 * time.Second}
	if err := s.Send(context.Background(), Message{To: "a@example.com", Subject: "x"}); err == nil {
		t.Error("expected a connection error")
	}
}

func TestLogSender(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	(&LogSender{Logger: logger}).Send(context.Background(), Message{To: "a@example.com", Subject: "s", Body: "secret-link"})
	if strings.Contains(buf.String(), "secret-link") || !strings.Contains(buf.String(), "a@example.com") {
		t.Errorf("body must be omitted unless IncludeBody: %s", buf.String())
	}
	buf.Reset()
	(&LogSender{Logger: logger, IncludeBody: true}).Send(context.Background(), Message{To: "a@example.com", Body: "secret-link"})
	if !strings.Contains(buf.String(), "secret-link") {
		t.Error("body missing with IncludeBody")
	}
}
