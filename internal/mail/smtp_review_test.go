package mail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func localSMTP(t *testing.T, serve func(net.Conn) error) (SMTP, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err == nil {
				err = serve(conn)
			}
		}
		done <- err
	}()
	return SMTP{Host: host, Port: port, From: "codes@sidebet.app"}, done
}

func TestSMTPCancelClosesConnection(t *testing.T) {
	accepted := make(chan struct{})
	sender, peer := localSMTP(t, func(conn net.Conn) error {
		close(accepted)
		// A stalled server sends no greeting. The client must close the socket.
		_, err := conn.Read(make([]byte, 1))
		return err
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		sent <- sender.Send(ctx, "student@example.edu", "subject", "body")
	}()
	select {
	case <-accepted:
		cancel()
	case <-ctx.Done():
		t.Fatal("SMTP connection was never accepted")
	}
	if err := <-sent; !errors.Is(err, context.Canceled) {
		t.Errorf("Send returned %v, want context.Canceled", err)
	}
	if err := <-peer; !errors.Is(err, io.EOF) {
		t.Fatalf("SMTP peer read got %v, want EOF after cancellation", err)
	}
}

func TestSMTPDisplayNameUsesBareEnvelopeAddress(t *testing.T) {
	const from = "sidebet <codes@sidebet.app>"
	sender, peer := localSMTP(t, func(conn net.Conn) error {
		wire := textproto.NewConn(conn)
		if err := wire.PrintfLine("220 test ESMTP"); err != nil {
			return err
		}
		for _, step := range []struct{ prefix, reply string }{
			{"EHLO ", "250-test\r\n250 AUTH PLAIN"},
			{"AUTH PLAIN ", "235 authenticated"},
			{"MAIL FROM:<codes@sidebet.app>", "250 sender accepted"},
			{"RCPT TO:<student@example.edu>", "250 recipient accepted"},
			{"DATA", "354 send message"},
		} {
			line, err := wire.ReadLine()
			if err != nil {
				return err
			}
			if !strings.HasPrefix(line, step.prefix) {
				return fmt.Errorf("got %q, want prefix %q", line, step.prefix)
			}
			if err := wire.PrintfLine("%s", step.reply); err != nil {
				return err
			}
		}
		msg, err := wire.ReadDotBytes()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(string(msg), "From: "+from+"\n") {
			return fmt.Errorf("message lost display name: %q", msg)
		}
		if err := wire.PrintfLine("250 queued"); err != nil {
			return err
		}
		if line, err := wire.ReadLine(); err != nil || line != "QUIT" {
			return fmt.Errorf("got %q (%v), want QUIT", line, err)
		}
		return wire.PrintfLine("221 goodbye")
	})
	sender.From = from
	sender.User, sender.Pass = "test-user", "test-pass"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := sender.Send(ctx, "student@example.edu", "subject", "body")
	if peerErr := <-peer; peerErr != nil {
		t.Fatal(peerErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}
