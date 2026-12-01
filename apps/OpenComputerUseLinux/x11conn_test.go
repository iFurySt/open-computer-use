package main

// The X connection's bounds against fake servers on a socket path (T30's silent-X fake): one that accepts and never
// answers the setup, one that answers the setup and then goes silent, and one that answers slowly but steadily.

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

// fakeX listens on a socket and runs serve for each connection; the display string dialX takes for it.
func fakeX(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ocux")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "x")+":5")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return filepath.Join(dir, "x") + ":5"
}

// answerSetup reads a setup request and accepts it (resource base and mask are all xgb reads).
func answerSetup(conn net.Conn) []byte {
	head := make([]byte, 12)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil
	}
	rest := make([]byte, (int(binary.LittleEndian.Uint16(head[6:]))+3)&^3+(int(binary.LittleEndian.Uint16(head[8:]))+3)&^3)
	_, _ = io.ReadFull(conn, rest)
	reply := make([]byte, 8+32)
	reply[0] = 1
	binary.LittleEndian.PutUint16(reply[2:], 11)
	binary.LittleEndian.PutUint16(reply[6:], 8)
	binary.LittleEndian.PutUint32(reply[12:], 0x04000000)
	binary.LittleEndian.PutUint32(reply[16:], 0x001fffff)
	_, _ = conn.Write(reply)
	return append(head, rest...)
}

// answerFocus replies to GetInputFocus requests (4 bytes each), each after delay.
func answerFocus(conn net.Conn, delay time.Duration) {
	request := make([]byte, 4)
	for seq := uint16(1); ; seq++ {
		if _, err := io.ReadFull(conn, request); err != nil {
			return
		}
		time.Sleep(delay)
		reply := make([]byte, 32)
		reply[0] = 1
		binary.LittleEndian.PutUint16(reply[2:], seq)
		if _, err := conn.Write(reply); err != nil {
			return
		}
	}
}

func TestDialXRefusesAServerThatNeverAnswersItsSetup(t *testing.T) {
	display := fakeX(t, func(conn net.Conn) { time.Sleep(10 * time.Second) })
	start := time.Now()
	_, _, err := dialX(display, 200*time.Millisecond)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("dialX = %v after %v, want an error within the limit", err, time.Since(start))
	}
}

func TestWatchEndsARequestASilentServerNeverAnswers(t *testing.T) {
	display := fakeX(t, func(conn net.Conn) {
		answerSetup(conn)
		time.Sleep(10 * time.Second)
	})
	conn, sock, err := dialX(display, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	stop := sock.watch(200 * time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := xproto.GetInputFocus(conn).Reply(); err == nil || !errors.Is(err, io.EOF) || time.Since(start) > 2*time.Second {
		t.Fatalf("reply = %v after %v, want io.EOF within the limit", err, time.Since(start))
	}
	if !sock.closed.Load() {
		t.Fatal("the socket should be marked closed, so the next caller dials again")
	}
}

func TestWatchKeepsAServerThatKeepsAnswering(t *testing.T) {
	display := fakeX(t, func(conn net.Conn) {
		answerSetup(conn)
		answerFocus(conn, 60*time.Millisecond)
	})
	conn, sock, err := dialX(display, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	stop := sock.watch(150 * time.Millisecond)
	defer stop()
	for i := 0; i < 6; i++ { // 360 ms in all, more than twice the limit, each answer well inside it
		if _, err := xproto.GetInputFocus(conn).Reply(); err != nil {
			t.Fatalf("round trip %d: %v", i, err)
		}
	}
}

func TestSetupCarriesTheCookieOfTheDialledDisplay(t *testing.T) {
	host, _ := os.Hostname()
	entry := func(display, cookie string) []byte {
		var b []byte
		field := func(s string) { b = binary.BigEndian.AppendUint16(b, uint16(len(s))); b = append(b, s...) }
		b = binary.BigEndian.AppendUint16(b, 256)
		field(host)
		field(display)
		field("MIT-MAGIC-COOKIE-1")
		field(cookie)
		return b
	}
	file := filepath.Join(t.TempDir(), "Xauthority")
	if err := os.WriteFile(file, append(entry("0", "cookie-for-display-0"), entry("5", "cookie-for-display-5")...), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XAUTHORITY", file)
	got := make(chan []byte, 1)
	display := fakeX(t, func(conn net.Conn) { got <- answerSetup(conn) })
	if _, _, err := dialX(display, time.Second); err != nil {
		t.Fatal(err)
	}
	setup := <-got
	if want := xSetupRequest("MIT-MAGIC-COOKIE-1", []byte("cookie-for-display-5")); string(setup) != string(want) {
		t.Fatalf("setup request = %q, want the display 5 cookie %q", setup, want)
	}
}
