package main

import (
	"context"
	"time"

	sdk "github.com/CherryHQ/cherry-computer-use/packages/runtime-go"
	"github.com/CherryHQ/cherry-computer-use/packages/runtime-go/webcdp"
)

// resolveWebInput resolves the DevTools page that belongs to this window while observing it. Doing it
// here keeps the action path deterministic: the channel is known before input is sent, instead of
// being inferred from whether typing appeared to work.
func resolveWebInput(ctx context.Context, target windowsTarget) *webcdp.Endpoint {
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	endpoint, err := webcdp.Resolve(timeout, target.PID, target.Title)
	if err != nil {
		return nil
	}
	return endpoint
}

// InputChannel reports the channel resolved for this particular observation.
func (d *windowsDesktop) InputChannel(_ context.Context, _ sdk.Target, observation sdk.Observation) (sdk.InputChannel, error) {
	if endpoint := observation.Native.(windowsObservation).Endpoint; endpoint != nil {
		return sdk.PageInputChannel(endpoint.Target.Title), nil
	}
	return sdk.AccessibleInputChannel(), nil
}

// deliverWebInput sends text and key input to a Chromium or Electron page. A nil error means the page
// took the input; ErrNotDelivered means the page ignored it and the caller must not retry elsewhere.
func deliverWebInput(ctx context.Context, endpoint *webcdp.Endpoint, action sdk.Action) error {
	if !webcdp.Enabled() {
		return webcdp.ErrUnavailable
	}
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	input := webcdp.Input{Endpoint: endpoint}
	switch action.Type {
	case "typeText":
		return input.InsertText(timeout, action.Text)
	case "pressKey":
		return input.PressKey(timeout, action.Key)
	}
	return webcdp.ErrUnavailable
}
