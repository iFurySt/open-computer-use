package main

// Reaching the X server with every step bounded. xgb dials and waits without a limit and keeps its socket to itself,
// so a server that accepts and then says nothing hangs the first request for ever. Here
// the socket is ours: dialled and handshaken within connectTimeout, and closed when the server owes an answer for
// longer, which ends every Reply waiting on it with io.EOF. A closed connection is dialled again by the next caller
// (T9). xgb.NewConnNet looks up the X authority for no display at all, so the setup request carries the cookie
// found here for the display that is really dialled.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jezek/xgb"
)

// xSocket is the X connection's socket with the time of the last byte the server sent.
type xSocket struct {
	net.Conn
	heard  atomic.Int64 // unix nanoseconds
	closed atomic.Bool
	setup  []byte // the setup request sent in place of xgb's (its first write); nil once sent
}

func (s *xSocket) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	if n > 0 {
		s.heard.Store(time.Now().UnixNano())
	}
	if err != nil {
		s.closed.Store(true)
	}
	return n, err
}

// Write sends the setup request built here instead of xgb's: the handshake in NewConnNet writes it first, before
// any goroutine of xgb's runs.
func (s *xSocket) Write(p []byte) (int, error) {
	if setup := s.setup; setup != nil {
		s.setup = nil
		if _, err := s.Conn.Write(setup); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	n, err := s.Conn.Write(p)
	if err != nil {
		s.closed.Store(true)
	}
	return n, err
}

func (s *xSocket) Close() error {
	s.closed.Store(true)
	return s.Conn.Close()
}

// watch guards one operation: when the server has sent nothing for limit while it runs, the socket closes, so a
// Reply the operation waits on returns io.EOF instead of blocking for ever. A healthy server answers a round trip in
// well under a millisecond and its largest reply (a 4 MiB GetImage band) in tens of milliseconds.
func (s *xSocket) watch(limit time.Duration) (stop func()) {
	var mu sync.Mutex
	done, start := false, time.Now().UnixNano()
	var timer *time.Timer
	timer = time.AfterFunc(limit, func() {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		if wait := limit - time.Duration(time.Now().UnixNano()-max(start, s.heard.Load())); wait > 0 {
			timer.Reset(wait)
			return
		}
		_ = s.Close()
	})
	return func() {
		mu.Lock()
		done = true
		timer.Stop()
		mu.Unlock()
	}
}

// dialX connects to display as Xlib names it (":N", "unix:N", "host:N" or "/path/to/socket:N", each with an
// optional ".screen"), with the dial and the setup handshake bounded by limit.
func dialX(display string, limit time.Duration) (*xgb.Conn, *xSocket, error) {
	host, number, err := parseDisplay(display)
	if err != nil {
		return nil, nil, err
	}
	network, address := xSocketAddress(host, number)
	xgb.Logger = log.New(io.Discard, "", 0)
	raw, err := net.DialTimeout(network, address, limit)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot connect to the X server %s: %w", display, err)
	}
	name, data := xAuthority(host, number)
	sock := &xSocket{Conn: raw, setup: xSetupRequest(name, data)}
	_ = raw.SetDeadline(time.Now().Add(limit))
	conn, err := xgb.NewConnNet(sock)
	if err != nil {
		raw.Close()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, nil, fmt.Errorf("the X server %s accepted the connection but did not answer its setup within %v", display, limit)
		}
		return nil, nil, fmt.Errorf("the X server %s refused the connection: %w", display, err)
	}
	_ = raw.SetDeadline(time.Time{})
	sock.heard.Store(time.Now().UnixNano())
	return conn, sock, nil
}

// xSocketAddress is where display number on host listens: the local socket, a launchd socket path, or TCP 6000+N.
func xSocketAddress(host, number string) (string, string) {
	if strings.HasPrefix(host, "/") {
		return "unix", host + ":" + number
	}
	if host != "" && host != "unix" {
		port, _ := strconv.Atoi(number)
		return "tcp", net.JoinHostPort(host, strconv.Itoa(6000+port))
	}
	return "unix", "/tmp/.X11-unix/X" + number
}

// parseDisplay splits a DISPLAY value into its host (a host name, "unix", a socket path or empty) and display number.
func parseDisplay(display string) (string, string, error) {
	colon := strings.LastIndex(display, ":")
	if colon < 0 {
		return "", "", fmt.Errorf("DISPLAY %q names no display number", display)
	}
	number, _, _ := strings.Cut(display[colon+1:], ".")
	if _, err := strconv.Atoi(number); err != nil || number == "" {
		return "", "", fmt.Errorf("DISPLAY %q names no display number", display)
	}
	return display[:colon], number, nil
}

// xAuthority is the cookie Xlib would send to display number on host: the first Xauthority entry for this machine
// (or for any address) and for that display (or for every display).
func xAuthority(host, number string) (string, []byte) {
	path := os.Getenv("XAUTHORITY")
	if path == "" {
		path = os.Getenv("HOME") + "/.Xauthority"
	}
	file, err := os.ReadFile(path)
	if err != nil {
		return "", nil
	}
	local, _ := os.Hostname()
	if host != "" && host != "unix" && host != "localhost" && !strings.HasPrefix(host, "/") {
		local = host
	}
	const familyLocal, familyWild = 256, 65535
	for rest := file; len(rest) >= 2; {
		family := binary.BigEndian.Uint16(rest)
		fields := make([][]byte, 4) // address, display number, name, data
		rest = rest[2:]
		for i := range fields {
			if fields[i], rest = xAuthField(rest); fields[i] == nil {
				return "", nil
			}
		}
		addressMatches := family == familyWild || (family == familyLocal && string(fields[0]) == local)
		if addressMatches && (len(fields[1]) == 0 || string(fields[1]) == number) {
			return string(fields[2]), fields[3]
		}
	}
	return "", nil
}

// xAuthField reads one length-prefixed Xauthority field; nil when the file ends inside it.
func xAuthField(b []byte) ([]byte, []byte) {
	if len(b) < 2 {
		return nil, nil
	}
	n := int(binary.BigEndian.Uint16(b))
	if len(b) < 2+n {
		return nil, nil
	}
	return b[2 : 2+n : 2+n], b[2+n:]
}

// xSetupRequest is the connection setup request (little-endian, protocol 11.0) with this authorization.
func xSetupRequest(name string, data []byte) []byte {
	pad := func(n int) int { return (n + 3) &^ 3 }
	buf := make([]byte, 12+pad(len(name))+pad(len(data)))
	buf[0] = 'l'
	binary.LittleEndian.PutUint16(buf[2:], 11)
	binary.LittleEndian.PutUint16(buf[6:], uint16(len(name)))
	binary.LittleEndian.PutUint16(buf[8:], uint16(len(data)))
	copy(buf[12:], name)
	copy(buf[12+pad(len(name)):], data)
	return buf
}
