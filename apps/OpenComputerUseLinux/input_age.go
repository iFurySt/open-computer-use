package main

import (
	"context"
	"time"

	sdk "github.com/CherryHQ/cherry-computer-use/packages/runtime-go"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/screensaver"
	"github.com/jezek/xgb/xproto"
)

func (d *linuxDesktop) CheckInputSource(ctx context.Context) error {
	_, err := d.idleTime(ctx, false)
	return err
}

func (d *linuxDesktop) InputAge(ctx context.Context) (time.Duration, error) {
	return d.idleTime(ctx, true)
}

func (d *linuxDesktop) idleTime(ctx context.Context, sample bool) (time.Duration, error) {
	if d.engine.Wayland() {
		return 0, sdk.Error("UNSUPPORTED_CAPABILITY", "XWayland cannot establish compositor-wide idle time")
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	display := d.engine.Display()
	if display == "" {
		return 0, sdk.Error("INPUT_ACTIVITY_UNKNOWN", "No X11 display")
	}
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	stop := context.AfterFunc(probe, conn.Close)
	defer stop()
	if err := screensaver.Init(conn); err != nil {
		return 0, err
	}
	if !sample {
		return 0, probe.Err()
	}
	root := xproto.Setup(conn).DefaultScreen(conn).Root
	reply, err := screensaver.QueryInfo(conn, xproto.Drawable(root)).Reply()
	if err != nil {
		return 0, err
	}
	if reply == nil || probe.Err() != nil {
		return 0, sdk.Error("INPUT_ACTIVITY_UNKNOWN", "Cannot read X11 idle time")
	}
	return time.Duration(reply.MsSinceUserInput) * time.Millisecond, nil
}
