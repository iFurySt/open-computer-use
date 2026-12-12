package main

// Pure-Go X11 CLIPBOARD selection owner and reader (ICCCM 2): owned and
// converted with a server timestamp, ownership verified, arbitrary payload sizes
// via INCR transfers, and in-place clipboard restore that never clobbers a copy
// made by another client in the meantime.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

const (
	clipboardWait  = 2 * time.Second
	clipboardLimit = 64 << 20
	incrTransfers  = 8
	incrIdle       = 30 * time.Second
)

var clipboardAtomNames = []string{"CLIPBOARD", "UTF8_STRING", "TARGETS", "INCR", "OCU_CLIP", "OCU_TIME", "STRING", "TEXT", "text/plain;charset=utf-8"}

type x11Clipboard struct {
	mu       sync.Mutex
	conn     *xgb.Conn
	sock     *xSocket
	window   xproto.Window
	atoms    map[string]xproto.Atom
	maxChunk int
	notify   chan xproto.SelectionNotifyEvent
	props    chan xproto.PropertyNotifyEvent
	text     sync.Mutex
	owned    *string
	ownedAt  xproto.Timestamp
	lost     chan struct{}
	taken    chan struct{}
	sends    map[[2]uint32]*incrSend
}

type incrSend struct {
	target xproto.Atom
	data   []byte
	done   bool
	last   time.Time
}

var clipboardX = &x11Clipboard{}

func (c *x11Clipboard) start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil && !c.sock.closed.Load() {
		return nil
	}
	conn, sock, err := dialX(strings.TrimSpace(os.Getenv("DISPLAY")), connectTimeout)
	if err != nil {
		return err
	}
	stop := sock.watch(connectTimeout)
	defer stop()
	window, err := c.makeWindow(conn)
	if err != nil {
		conn.Close()
		return err
	}
	atoms, err := internAtoms(conn, clipboardAtomNames)
	if err != nil {
		conn.Close()
		return err
	}
	c.conn, c.sock, c.window, c.atoms = conn, sock, window, atoms
	c.maxChunk = (int(xproto.Setup(conn).MaximumRequestLength)*4 - 24) &^ 3
	c.notify, c.props = make(chan xproto.SelectionNotifyEvent, 4), make(chan xproto.PropertyNotifyEvent, 256)
	go c.loop(conn, c.notify, c.props)
	return nil
}

func (c *x11Clipboard) makeWindow(conn *xgb.Conn) (xproto.Window, error) {
	screen := xproto.Setup(conn).DefaultScreen(conn)
	window, err := xproto.NewWindowId(conn)
	if err != nil {
		return 0, err
	}
	err = xproto.CreateWindowChecked(conn, screen.RootDepth, window, screen.Root, 0, 0, 1, 1, 0,
		xproto.WindowClassInputOutput, screen.RootVisual, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange}).Check()
	return window, err
}

func internAtoms(conn *xgb.Conn, names []string) (map[string]xproto.Atom, error) {
	cookies := make([]xproto.InternAtomCookie, len(names))
	for i, name := range names {
		cookies[i] = xproto.InternAtom(conn, false, uint16(len(name)), name)
	}
	atoms := map[string]xproto.Atom{}
	for i, name := range names {
		reply, err := cookies[i].Reply()
		if err != nil {
			return nil, fmt.Errorf("cannot intern %s: %w", name, err)
		}
		atoms[name] = reply.Atom
	}
	return atoms, nil
}

func (c *x11Clipboard) loop(conn *xgb.Conn, notify chan xproto.SelectionNotifyEvent, props chan xproto.PropertyNotifyEvent) {
	for {
		event, err := conn.WaitForEvent()
		if event == nil && err == nil {
			return
		}
		switch e := event.(type) {
		case xproto.SelectionNotifyEvent:
			select {
			case notify <- e:
			default:
			}
		case xproto.SelectionRequestEvent:
			c.answer(e)
		case xproto.SelectionClearEvent:
			c.lose()
		case xproto.PropertyNotifyEvent:
			if e.Window == c.window {
				select {
				case props <- e:
				default:
				}
			} else if e.State == xproto.PropertyDelete {
				c.sendNext(e.Window, e.Atom)
			}
		}
	}
}

func (c *x11Clipboard) lose() {
	c.text.Lock()
	defer c.text.Unlock()
	if c.owned != nil {
		c.owned = nil
		close(c.lost)
	}
}

func (c *x11Clipboard) serverTime() (xproto.Timestamp, error) {
	drain(c.props)
	xproto.ChangeProperty(c.conn, xproto.PropModeAppend, c.window, c.atoms["OCU_TIME"], xproto.AtomString, 8, 0, nil)
	for deadline := time.After(clipboardWait); ; {
		select {
		case e := <-c.props:
			if e.Atom == c.atoms["OCU_TIME"] {
				return e.Time, nil
			}
		case <-deadline:
			return 0, errors.New("the X server did not report its time")
		}
	}
}

func drain[T any](events chan T) {
	for len(events) > 0 {
		<-events
	}
}

func (c *x11Clipboard) own(text string) (<-chan struct{}, error) {
	if err := c.start(); err != nil {
		return nil, err
	}
	stop := c.sock.watch(connectTimeout)
	defer stop()
	stamp, err := c.serverTime()
	if err != nil {
		return nil, err
	}
	c.lose()
	c.text.Lock()
	lost := make(chan struct{})
	owned := text
	c.owned, c.ownedAt, c.lost, c.taken, c.sends = &owned, stamp, lost, make(chan struct{}), map[[2]uint32]*incrSend{}
	c.text.Unlock()
	if err := xproto.SetSelectionOwnerChecked(c.conn, c.window, c.atoms["CLIPBOARD"], stamp).Check(); err != nil {
		return nil, err
	}
	owner, err := xproto.GetSelectionOwner(c.conn, c.atoms["CLIPBOARD"]).Reply()
	if err != nil {
		return nil, err
	}
	if owner.Owner != c.window {
		c.lose()
		return nil, errors.New("the X server did not make this process the clipboard's owner (another client took it at once)")
	}
	return lost, nil
}

func (c *x11Clipboard) answer(e xproto.SelectionRequestEvent) {
	property := e.Property
	if property == 0 {
		property = e.Target
	}
	if !c.serve(e, property) {
		property = 0
	}
	notify := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: property}
	xproto.SendEvent(c.conn, false, e.Requestor, 0, string(notify.Bytes()))
}

func (c *x11Clipboard) serve(e xproto.SelectionRequestEvent, property xproto.Atom) bool {
	c.text.Lock()
	defer c.text.Unlock()
	if c.owned == nil || (e.Time != xproto.TimeCurrentTime && e.Time < c.ownedAt) {
		return false
	}
	textTargets := []xproto.Atom{c.atoms["UTF8_STRING"], c.atoms["STRING"], c.atoms["TEXT"], c.atoms["text/plain;charset=utf-8"]}
	if e.Target == c.atoms["TARGETS"] {
		atoms := append([]xproto.Atom{c.atoms["TARGETS"]}, textTargets...)
		data := make([]byte, 0, len(atoms)*4)
		for _, atom := range atoms {
			data = append(data, byte(atom), byte(atom>>8), byte(atom>>16), byte(atom>>24))
		}
		xproto.ChangeProperty(c.conn, xproto.PropModeReplace, e.Requestor, property, xproto.AtomAtom, 32, uint32(len(atoms)), data)
		return true
	}
	if !containsAtom(textTargets, e.Target) {
		return false
	}
	data := []byte(*c.owned)
	if len(data) <= c.maxChunk {
		xproto.ChangeProperty(c.conn, xproto.PropModeReplace, e.Requestor, property, e.Target, 8, uint32(len(data)), data)
		c.handedOver()
		return true
	}
	return c.startIncr(e.Requestor, property, e.Target, data)
}

func (c *x11Clipboard) handedOver() {
	if c.taken == nil {
		return
	}
	select {
	case <-c.taken:
	default:
		close(c.taken)
	}
}

func (c *x11Clipboard) offer(text string) (taken <-chan struct{}, lost <-chan struct{}, err error) {
	lostCh, err := c.own(text)
	if err != nil {
		return nil, nil, err
	}
	c.text.Lock()
	defer c.text.Unlock()
	return c.taken, lostCh, nil
}

func (c *x11Clipboard) restoreInPlace(lost <-chan struct{}, saved string, clear bool) bool {
	c.text.Lock()
	defer c.text.Unlock()
	if c.owned == nil || c.lost != lost {
		return false
	}
	select {
	case <-lost:
		return false
	default:
	}
	if clear {
		c.owned = nil
		close(c.lost)
		if c.conn != nil && !c.sock.closed.Load() {
			xproto.SetSelectionOwner(c.conn, xproto.WindowNone, c.atoms["CLIPBOARD"], c.ownedAt)
		}
		return true
	}
	restored := saved
	c.owned = &restored
	c.sends = map[[2]uint32]*incrSend{}
	return true
}

func containsAtom(atoms []xproto.Atom, atom xproto.Atom) bool {
	for _, a := range atoms {
		if a == atom {
			return true
		}
	}
	return false
}

func (c *x11Clipboard) startIncr(requestor xproto.Window, property, target xproto.Atom, data []byte) bool {
	for key, send := range c.sends {
		if time.Since(send.last) > incrIdle {
			delete(c.sends, key)
		}
	}
	if len(c.sends) >= incrTransfers {
		return false
	}
	xproto.ChangeWindowAttributes(c.conn, requestor, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange})
	size := uint32(len(data))
	xproto.ChangeProperty(c.conn, xproto.PropModeReplace, requestor, property, c.atoms["INCR"], 32, 1,
		[]byte{byte(size), byte(size >> 8), byte(size >> 16), byte(size >> 24)})
	c.sends[[2]uint32{uint32(requestor), uint32(property)}] = &incrSend{target: target, data: data, last: time.Now()}
	return true
}

func (c *x11Clipboard) sendNext(requestor xproto.Window, property xproto.Atom) {
	c.text.Lock()
	defer c.text.Unlock()
	key := [2]uint32{uint32(requestor), uint32(property)}
	send, ok := c.sends[key]
	if !ok {
		return
	}
	if send.done {
		delete(c.sends, key)
		return
	}
	chunk := send.data[:min(len(send.data), c.maxChunk)]
	send.data, send.done, send.last = send.data[len(chunk):], len(chunk) == 0, time.Now()
	xproto.ChangeProperty(c.conn, xproto.PropModeReplace, requestor, property, send.target, 8, uint32(len(chunk)), chunk)
	if send.done {
		c.handedOver()
	}
}

func (c *x11Clipboard) read() (string, error) {
	if err := c.start(); err != nil {
		return "", err
	}
	c.text.Lock()
	if c.owned != nil {
		text := *c.owned
		c.text.Unlock()
		return text, nil
	}
	c.text.Unlock()
	stop := c.sock.watch(connectTimeout)
	defer stop()
	stamp, err := c.serverTime()
	if err != nil {
		return "", err
	}
	return c.convert(stamp)
}

func (c *x11Clipboard) convert(stamp xproto.Timestamp) (string, error) {
	drain(c.notify)
	xproto.ConvertSelection(c.conn, c.window, c.atoms["CLIPBOARD"], c.atoms["UTF8_STRING"], c.atoms["OCU_CLIP"], stamp)
	select {
	case e := <-c.notify:
		if e.Property == 0 {
			return "", nil
		}
		value, kind, err := c.take(e.Property)
		if err != nil || kind != c.atoms["INCR"] {
			return string(value), err
		}
		return c.readIncr(e.Property)
	case <-time.After(clipboardWait):
		return "", errors.New("the clipboard owner did not answer")
	}
}

func (c *x11Clipboard) take(property xproto.Atom) ([]byte, xproto.Atom, error) {
	var value []byte
	for offset := uint32(0); ; {
		reply, err := xproto.GetProperty(c.conn, false, c.window, property, xproto.GetPropertyTypeAny, offset, 1<<20).Reply()
		if err != nil {
			return nil, 0, err
		}
		value = append(value, reply.Value...)
		if len(value) > clipboardLimit {
			return nil, 0, fmt.Errorf("the clipboard holds more than %d MiB of text", clipboardLimit>>20)
		}
		if reply.BytesAfter == 0 {
			xproto.DeleteProperty(c.conn, c.window, property)
			return value, reply.Type, nil
		}
		offset += uint32(len(reply.Value)) / 4
	}
}

func (c *x11Clipboard) readIncr(property xproto.Atom) (string, error) {
	if err := c.waitProperty(property, xproto.PropertyDelete); err != nil {
		return "", err
	}
	var text bytes.Buffer
	for {
		select {
		case e := <-c.props:
			if e.Atom != property || e.State != xproto.PropertyNewValue {
				continue
			}
			chunk, _, err := c.take(property)
			if err != nil {
				return "", err
			}
			if len(chunk) == 0 {
				return text.String(), nil
			}
			if text.Len()+len(chunk) > clipboardLimit {
				return "", fmt.Errorf("the clipboard holds more than %d MiB of text", clipboardLimit>>20)
			}
			text.Write(chunk)
		case <-time.After(clipboardWait):
			return "", fmt.Errorf("the clipboard owner stopped sending after %d bytes", text.Len())
		}
	}
}

func (c *x11Clipboard) waitProperty(property xproto.Atom, state byte) error {
	for deadline := time.After(clipboardWait); ; {
		select {
		case e := <-c.props:
			if e.Atom == property && e.State == state {
				return nil
			}
		case <-deadline:
			return errors.New("the clipboard owner did not start sending")
		}
	}
}
