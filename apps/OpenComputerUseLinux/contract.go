package main

// The error kinds: every error the runtime raises carries a code and how far the call got (delivery): a refusal
// reached nothing, an uncertain error may have acted, so it is read back rather than sent again. D-Bus failures are
// graded in one place, busKindOf, so a read that failed is never taken for absence and a write that went unanswered is
// never sent a second way.

import (
	"context"
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

// The codes.
const (
	codeInvalidArgs      = "INVALID_ARGS"
	codeNotSupported     = "NOT_SUPPORTED"
	codeAppNotFound      = "APP_NOT_FOUND"
	codePermDenied       = "PERM_DENIED"
	codeStale            = "STALE"
	codeStateUnavailable = "STATE_UNAVAILABLE"
	codeAppUnresponsive  = "APP_UNRESPONSIVE"
	codeDisabled         = "DISABLED"
	codeActionFailed     = "ACTION_FAILED"
)

// The delivery values.
const (
	deliveryNotDelivered = "not_delivered"
	deliveryUncertain    = "uncertain"
	deliveryUnknown      = "unknown"
)

// The delivery of an action that succeeded.
const (
	deliveryUnverified = "delivered_unverified"
	deliveryVerified   = "delivered_verified"
	deliverySatisfied  = "satisfied_without_delivery"
)

// delivered is how an action that succeeded reached the app, carried on its result's structuredContent as macOS's
// Delivered is: the delivery, and the way it went (via: "atspi_action:<name>", "atspi_selection", "gtk_actions",
// "editable_text", "atspi_value", "keys", "xtest_click", "xtest_scroll", "xtest_drag", "portal", "atspi_device_events").
type delivered struct{ delivery, via string }

func unverifiedVia(via string) delivered { return delivered{deliveryUnverified, via} }
func verifiedVia(via string) delivered   { return delivered{deliveryVerified, via} }

// took is whether the app took the input: a write that was not sent (the toolkit declined it) says nothing.
func (d delivered) took() bool { return d.delivery != "" }

// toolError is an error that knows its code and how far it got.
type toolError struct {
	code     string
	delivery string
	text     string
}

func (e *toolError) Error() string { return e.text }

// refusal is an error raised before anything was sent to the app.
func refusal(code, text string) error {
	return &toolError{code: code, delivery: deliveryNotDelivered, text: text}
}

func refusalf(code, format string, args ...any) error {
	return refusal(code, fmt.Sprintf(format, args...))
}

// uncertain is an error after which the app may have acted: reading comes before any retry.
func uncertain(text string) error {
	return &toolError{code: codeActionFailed, delivery: deliveryUncertain, text: text}
}

// --- D-Bus failures -----------------------------------------------------------

// busKind is what a failed AT-SPI call proves.
type busKind int

const (
	busOther busKind = iota
	// busAppGone: the bus daemon answered for the app, which has left (ServiceUnknown, NameHasNoOwner).
	busAppGone
	// busObjectGone: the app has no such object any more (UnknownObject).
	busObjectGone
	// busUnsupported: the object never had that method or interface.
	busUnsupported
	// busNoAnswer: the call went out and no answer came in time (our deadline, NoReply, Timeout).
	busNoAnswer
	// busDenied: the bus refused the call (AccessDenied).
	busDenied
	// busClosed: our connection closed before the call was sent.
	busClosed
	// busRejected: the app's bridge rejected the arguments before running anything (InvalidArgs).
	busRejected
	// busSkipped: not sent, because the app left an earlier request unanswered (errNotSent).
	busSkipped
)

func busKindOf(err error) busKind {
	if errors.Is(err, context.DeadlineExceeded) {
		return busNoAnswer
	}
	if errors.Is(err, dbus.ErrClosed) {
		return busClosed
	}
	if errors.Is(err, errNotSent) {
		return busSkipped
	}
	var reply dbus.Error
	if !errors.As(err, &reply) {
		var pointer *dbus.Error
		if !errors.As(err, &pointer) {
			return busOther
		}
		reply = *pointer
	}
	switch reply.Name {
	case "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner":
		return busAppGone
	case "org.freedesktop.DBus.Error.UnknownObject":
		return busObjectGone
	case "org.freedesktop.DBus.Error.UnknownMethod", "org.freedesktop.DBus.Error.UnknownInterface",
		"org.freedesktop.DBus.Error.UnknownProperty", "org.freedesktop.DBus.Error.NotSupported":
		return busUnsupported
	case "org.freedesktop.DBus.Error.NoReply", "org.freedesktop.DBus.Error.Timeout", "org.freedesktop.DBus.Error.TimedOut":
		return busNoAnswer
	case "org.freedesktop.DBus.Error.AccessDenied", "org.freedesktop.DBus.Error.AuthFailed":
		return busDenied
	case "org.freedesktop.DBus.Error.InvalidArgs", "org.freedesktop.DBus.Error.InvalidSignature":
		return busRejected
	}
	return busOther
}

// readError is a failed read. A read changes nothing in the app, so whatever happened nothing was delivered; a read
// that went unanswered says the app is not answering, never that the thing is absent.
func readError(what string, err error) error {
	switch busKindOf(err) {
	case busAppGone:
		return refusalf(codeAppNotFound, "%s: the app has left the accessibility bus (it quit or crashed)", what)
	case busObjectGone:
		return refusalf(codeStale, "%s: the element is gone from the app; read the window again", what)
	case busUnsupported:
		return refusalf(codeNotSupported, "%s: the element does not offer it, so reading the window again will not help", what)
	case busNoAnswer, busSkipped:
		return refusalf(codeAppUnresponsive, "%s: the app did not answer in time (it is busy or stopped); try again once it responds", what)
	case busDenied:
		return refusalf(codePermDenied, "%s: the accessibility bus refused the call", what)
	case busClosed:
		return refusalf(codeStateUnavailable, "%s: the accessibility bus connection closed; the next call reconnects", what)
	}
	return &toolError{code: codeActionFailed, delivery: deliveryNotDelivered, text: fmt.Sprintf("%s failed: %v", what, err)}
}

// writeError is a failed write or action. Only a failure that proves the app never ran it is not delivered; an
// unanswered call may land later (a stopped app runs its queue on SIGCONT), and an error reply from the app's own
// bridge does not say whether it acted first.
func writeError(what string, err error) error {
	switch busKindOf(err) {
	case busAppGone, busObjectGone, busUnsupported, busDenied, busClosed, busRejected, busSkipped:
		return readError(what, err)
	case busNoAnswer:
		return uncertain(what + ": the app did not answer in time, and it may still act on it. Read the window before trying again; a repeat could act twice.")
	}
	return uncertain(fmt.Sprintf("%s: the app answered with an error (%v), and it may have acted anyway. Read the window before trying again.", what, err))
}
