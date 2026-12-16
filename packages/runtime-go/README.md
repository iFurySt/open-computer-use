# Native SDK session (Go)

Shared by the Windows and Linux executables. This package implements the
[SDK protocol](../../protocol/README.md), independently of the legacy MCP server.
It supports initialization, capability/permission queries, app control sessions, cancellation and shutdown.
`Desktop` owns opaque app/snapshot/element identities and combines `DesktopDriver`
observation with snapshot-scoped actions. Windows implements `ActionDriver` through
the existing PowerShell engine for all seven actions, including window-relative
coordinate clicks. Linux implements `ActionDriver` with its shared AT-SPI/X11 engine;
its global-input actions require `allowGlobalInput`, and Wayland keys also its
`remoteDesktop` permission. Drivers that implement `PermissionDriver` answer
`getPermissionStatus` and `requestPermissions`; others report no permissions. Drivers keep
native references outside wire data.

`WindowDriver` provides session-scoped enumeration and explicit targeting.
[Control queries](control_query.go) filter one frame before transmission.
Only one complete, unique result can be acted on. Compact observations retain
stable tree slots while rotating snapshot references. `DeliveryDriver` reports
the completed channel. [Input gaps](input_gap.go) park one disruptive request
while continuing to service reads and cancellation. The guard needs a Windows
input session or an X11 idle counter. Wayland rejects it.

`webcdp` (subpackage) delivers text and key input to Chromium and Electron pages over the Chrome
DevTools Protocol. It is platform neutral by design: the platform driver supplies the process ID and
window title, the package finds the endpoint (`--remote-debugging-port` or `DevToolsActivePort` inside
`--user-data-dir`), selects the matching page target and sends `Input.insertText` /
`Input.dispatchKeyEvent`. The page channel is resolved once per observation (`Resolve`) and cached by the driver, so actions
never send input to find out whether input works. Text is read back to confirm delivery:
`ErrUnavailable` means nothing was sent (safe to fall back), `ErrNotDelivered` means the page ignored
it and the caller must not retry through another channel. The WebSocket client is a
small RFC 6455 implementation, so this module keeps zero third-party dependencies.
`OPEN_COMPUTER_USE_DISABLE_CDP=1` turns the channel off. Windows and Linux drivers use it for
`typeText`/`pressKey` without an element target; the macOS Swift runtime mirrors the same contract
in `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/WebCDPInput.swift` and shares the same test vectors.

`ApplicationDriver` adds side-effect-free installed identity lookup and native
launch with identity revalidation. `resolveApp` preserves running-only rebinding,
rejects ambiguity/mismatched identities before effects, and waits for the matching
accessible window after dispatch. App lists, sessions and snapshots carry the same
optional installed identity. Windows uses AppsFolder/executables; Linux uses XDG
desktop entries with D-Bus activation or Exec. Desktop activation policy may foreground launched apps.

Each app control context owns its snapshots and cancellation state. Observation
and action require its `appSessionId`. App stop/state messages bypass the ordinary
queue: stopping cancels active work, prevents queued work from starting and waits
for cleanup. A failed stop disables desktop operations instead of reporting success.
Windows pairs directed button/key messages with releases in `finally` blocks and
checks cancellation during repeated input; it does not use global input or overlays.

The reader continues receiving control messages while one backend request executes.
Cancellation settles the original request only when its backend returns. Shutdown
waits for requests and backend cleanup before acknowledging, with bounded waits.
The caller owns the input/output streams and transfers their lifetime to `Serve`.

Run `go test -race ./...` in this directory. The tests cover framing, ownership,
cancellation, EOF, backpressure, app-stop under a full queue, context isolation, cleanup failures, stale/foreign snapshots and
completed-action receipts surviving failed observation. Unknown action effects
disable subsequent desktop operations. Real platform tests live in
[protocol/desktop.test.mjs](../../protocol/desktop.test.mjs). JSON decoding and framing use Go's standard library; this limited
server does not need a bidirectional JSON-RPC client or MCP implementation.
