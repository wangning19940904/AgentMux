package mailer

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/config"
)

// fakeSMTP accepts one message over plain SMTP and records it.
type fakeSMTP struct {
	listener net.Listener
	got      chan string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &fakeSMTP{listener: listener, got: make(chan string, 1)}
	t.Cleanup(func() { _ = listener.Close() })
	go server.serve()
	return server
}

func (f *fakeSMTP) port() int { return f.listener.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve() {
	conn, err := f.listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	write := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	write("220 fake ESMTP")
	var transcript strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		transcript.WriteString(line + "\n")
		switch {
		case strings.HasPrefix(line, "EHLO"):
			write("250-fake")
			write("250 AUTH PLAIN")
		case strings.HasPrefix(line, "AUTH PLAIN"):
			write("235 ok")
		case strings.HasPrefix(line, "MAIL FROM"), strings.HasPrefix(line, "RCPT TO"):
			write("250 ok")
		case line == "DATA":
			write("354 go on")
			for {
				data, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if data == ".\r\n" {
					break
				}
				transcript.WriteString(data)
			}
			write("250 queued")
		case line == "QUIT":
			write("221 bye")
			f.got <- transcript.String()
			return
		default:
			write("250 ok")
		}
	}
}

func TestSendDeliversAPlainTextMessage(t *testing.T) {
	server := newFakeSMTP(t)
	sender := New(config.MailConfig{
		Host: "127.0.0.1", Port: server.port(), Security: "none",
		Username: "agentmux", Password: "secret", From: "AgentMux <no-reply@example.com>",
	})
	err := sender.Send(context.Background(), Message{To: "alice@example.com", Subject: "Reset your AgentMux password", Text: "Open this link:\nhttps://example.com/?reset_token=abc"})
	if err != nil {
		t.Fatal(err)
	}
	got := <-server.got
	for _, want := range []string{
		"MAIL FROM:<no-reply@example.com>", "RCPT TO:<alice@example.com>", "AUTH PLAIN",
		"Subject: Reset your AgentMux password", "To: <alice@example.com>", "https://example.com/?reset_token=abc",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("transcript lacks %q:\n%s", want, got)
		}
	}
}

func TestSendRefusesHeaderInjectionAndNeedsConfiguration(t *testing.T) {
	var unset *SMTP = New(config.MailConfig{})
	if err := unset.Send(context.Background(), Message{To: "a@example.com"}); err != ErrNotConfigured {
		t.Fatalf("unconfigured = %v", err)
	}
	sender := New(config.MailConfig{Host: "127.0.0.1", Port: 1, From: "a@example.com", Security: "none"})
	if err := sender.Send(context.Background(), Message{To: "a@example.com", Subject: "hi\r\nBcc: x@example.com"}); err == nil || !strings.Contains(err.Error(), "line break") {
		t.Fatalf("injection = %v", err)
	}
	if err := sender.Send(context.Background(), Message{To: "not an address", Subject: "hi"}); err == nil {
		t.Fatal("a bad recipient was accepted")
	}
}
