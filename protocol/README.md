# SDK protocol v2

Status: client contract and Swift/Go lifecycle servers are implemented. The protocol has a separate entry point from MCP. macOS and Windows adapt their existing engines for discovery, observation and all seven actions; Linux shares its native AT-SPI/X11 engine with the CLI/MCP service; its global-input actions need `allowGlobalInput` and X11.

[schema.json](schema.json) is the source of wire types and validators. Run `npm run sdk:build` from the repository root to regenerate. The [SDK README](../packages/sdk/README.md) documents the consumer API and current implementation limits.

## Transport and ownership

Launch `serve --stdio --session-id <uuid>`. Use JSON-RPC 2.0 over stdin/stdout, with ASCII `Content-Length: <UTF-8 byte count>\r\n\r\n` headers followed by the JSON body. Stdout is protocol-only; stderr is drained separately. Requests use string IDs. No MCP `tools/call` wrapper, batch requests, server-to-client requests or extra notifications are needed in v2.

The client sends `initialize` with protocol version 2 and its session ID. The response must echo the session ID and version, report the runtime version, and acknowledge `ownership: 'private'`. Runtime version is informational for explicitly supplied paths; protocol compatibility is mandatory. Platform npm packages additionally match the SDK package version.

The native server must own a private control connection and its helper resources. On macOS, the SDK-launched executable is a proxy: it must start an isolated app agent under the app bundle's permission identity, forward requests asynchronously, and clean up on owner EOF. A successful proxy handshake alone does not prove these behaviors.

## Methods

| Method | Params definition | Result definition |
| --- | --- | --- |
| `initialize` | `InitializeInput` | `InitializeResult` |
| `configureTask` | `TaskOptions` | `TaskOptionsResult` |
| `getCapabilities` | `CapabilityRequest` | `Capabilities` |
| `getPermissionStatus` | empty object | `PermissionStatus` |
| `requestPermissions` | `PermissionRequest` | `PermissionStatus` |
| `listApps` | empty object | `AppList` |
| `resolveAppIdentity` | `AppIdentityInput` | `AppIdentity` |
| `resolveApp` | `ResolveAppInput` | `AppInfo` |
| `openAppSession` | `OpenAppSessionInput` | `AppSession` |
| `listAppSessions` | empty object | `AppSessionList` |
| `stopAppSession` | `AppSessionInput` | `StopAppSessionResult` |
| `listWindows` | `AppSessionInput` | `WindowList` |
| `getWindowInventory` | `AppSessionInput` | `WindowInventory` |
| `query` | `QueryInput` | `QueryResult` |
| `queryControls` | `ControlQueryInput` | `ControlPage` |
| `getAppState` | `ObserveInput` | `Snapshot` |
| `getAXState` | restricted `ObserveInput` | `Snapshot` |
| `act` | `Action` | `ActionResult` |
| `perform` | `Action` | `PerformResult` |
| `actWithDelivery` | `Action` | `ActionDeliveryResult` |
| `performWithDelivery` | `Action` | `PerformDeliveryResult` |
| `shutdown` | object containing the session ID | `ShutdownResult` |

The empty v2 capability request retains the legacy capability names. Clients
can request any nonempty subset of `["getWindowInventory", "queryControls", "actionDelivery", "compactAX", "inputGap", "pointerActivity"]`
in `extensions`. The SDK tries all six, drops the last extension on each
compatible discovery failure and finally tries the empty legacy request. Only an `INVALID_ARGUMENT` error with effect `none` allows
another discovery request within the original deadline. No input is retried.

The optional `inputGap` extension accepts `configureTask` with
`inputGap: { quietMs, maxWaitMs }` before opening any app session. The SDK
requires affirmative discovery before configuring the guard. Windows uses GetLastInputInfo in the current session. Linux uses the X11
screen saver extension and rejects Wayland, including XWayland. Without the option, the
runtime does not sample desktop input.

The runtime parks at most one disruptive request per connection before
acquiring desktop resources. It checks activity again before dispatch and
returns `USER_ACTIVE` or `INPUT_ACTIVITY_UNKNOWN` with effect `none` if the
check fails. Cancellation and stop retire parked work. Background reads can
complete first and supersede a parked snapshot. No event contents, timestamps
or window activity notices are produced by this check. See the
[SDK limits and guarded operations](../packages/sdk/README.md#waiting-for-a-gap-in-desktop-input).

The macOS `pointerActivity` extension is enabled only by setting
`pointerActivity: true` in `configureTask`. Check discovery first. Missing
Accessibility or Input Monitoring access returns `PERMISSION_REQUIRED`.
Windows and Linux report unsupported. The runtime observes button-down and
scroll events only for a controlled process, discarding events without a
matching observed window. `getWindowInventory` may include `pointerActivity` with
`source` (`externalInput` or `unknown`), `fromMs` and `toMs` in Unix milliseconds.
It does not consume the notice. Fresh observations supersede that window's
notice. Snapshots carry an opaque `pointerRevision` so a conditional write
can detect activity even after a fresh read of identical content. An interrupted
tap requires a new app session. See [pointer activity](../packages/sdk/README.md#observing-pointer-activity-in-a-macos-app).

The `compactAX` extension enables `getAXState`. It requires an
explicit window, AX enabled, screenshots disabled, no activation and no
window placement changes. Maximum tree limits are 5,000 nodes and 256 levels.
The response omits `tree.text` and may include `tree.focusedElementId` when a
unique nonsynthetic element matches the observed window's AX focus. Absence
means unknown. A hidden web area reported by the snapshot builder makes the
compact tree unavailable. The same native session, cancellation, ownership and
snapshot replacement rules apply as for `getAppState`. Windows and Linux return stable tree slots without focus information. [Revision comparison and replay](../packages/sdk/README.md#incremental-ax-observations)
run in the SDK. The SDK checks
[conditional locator actions](../packages/sdk/README.md#conditional-locator-actions)
against a fresh frame. The wire action uses that frame's snapshot ID and
element ID. The observer revision stays local to the SDK.

The `actionDelivery` extension exposes two opt-in methods. They wrap
the usual result in `{ appSessionId, delivery, result }`. Legacy action shapes
stay closed. The delivery field reports the final channel of a completed action.
It survives failed post-action observation. Windows reports UIA, targeted messages or page input. Linux reports AT-SPI,
global input or page input. The SDK validates the session on the wrapper and on
any nested snapshot or performance receipt. Failed actions are never replayed
through a legacy method.

On macOS, for a nonsecure AX text value, the extended methods can report `PARTIAL_INPUT`
with effect `possible` after a single `setValue` write. The original value must
be known, the last two readbacks must agree on a changed, nonempty strict prefix
or suffix, and full verification must have timed out. This error discloses no
field contents. The existing uncertain-effect stop applies. A keyboard receipt
alone cannot verify text. See [explicit edit verification](../packages/sdk/README.md#delivery-and-partial-input).

`queryControls` takes an explicit window and an exact selector. The
first call filters a bounded AX-only snapshot. `inspected` counts the rendered
records scanned and `matchCount` counts matches across the observed tree
before result paging. Both counts can understate the application's data.
`matches` contains only the requested page. The native runtime allows an
element action on that snapshot only for the unique match in a complete
observation. A follow-up observation from `act` keeps its usual shape.

A single-use `nextCursor` carries the snapshot ID and an opaque token. Echo
it as `cursor` with the same scope, selector and budgets. The runtime checks
the active session, access and window identity again. It returns the next
retained records or `STALE_SNAPSHOT`, without refreshing the AX tree.
The 64 KiB match-array and 1 MiB retention limits are independent of node,
depth, text and result-count limits. The `bytes` reason signals lost records.
Go drivers cap tree depth at 128 and report any depth truncation.

The original `listWindows` returns an array. The optional `getWindowInventory`
extension adds enumeration coverage and ownership. On Windows and Linux,
requesting this extension also enables the shared window identity in ordinary
observations and action readbacks on this private connection.

On macOS, `getWindowInventory` reads up to 100 entries from the controlled process's
AXWindows attribute. It returns `appSessionId`, `windows` and `complete` without
changing the active snapshot. A macOS app session retains the first AX window
identity for up to 1024 different window IDs. A reused ID with a different AX
identity is retired for that session. Enumeration skips it and reports
`complete: false`. A new session requires fresh window selection. A stopped
session releases the bindings. Windows binds the process lifetime and HWND. Linux binds the AT-SPI bus and
object path. Both hash these keys with the application session for addressing.
The separate `coordinationId` on windows and control pages omits the session
so private clients can compare identities. It grants no control rights. A matching session and window are required for
responses to `getAppState` and `query` with an explicit `windowId`. An ownership
mismatch closes the client. The [locator API](../packages/sdk/README.md#window-bound-controls-unreleased)
combines existing observations and actions in the SDK.

All servers implement lifecycle and app-session methods. macOS and Windows expose all seven engine actions; Linux supports semantic `click` (one left click on an element), `performSecondaryAction`, `setValue` (numbers through Value with range checks, text through EditableText, both read back) and `typeText` into the window's single focused editable field, replacing its selection. On X11, Linux also performs pointer, multiple and non-left clicks, `drag`, `pressKey`, `scroll` (page keys) and `typeText` without a focused field through XTEST, but only with `allowGlobalInput: true` (otherwise `PERMISSION_REQUIRED`). Keys require the observed X window to hold keyboard focus and pointer input requires that window under the point; coordinates are relative to that window and points outside it are rejected. A task-private guard process releases this runtime's held keys and buttons if it exits abnormally. On Wayland, `pressKey`, `scroll` and `typeText` without a focused field need `allowGlobalInput: true`. Compositors with the wlroots virtual keyboard (Sway, Hyprland) need no permission and can type any character; before each key the compositor's IPC must report the target's PID and observed title as the focused window, or, without known IPC, the window must be active over AT-SPI. On GNOME, the Cherry Computer Use Shell extension (`open-computer-use install-gnome-extension`, then log in again) serves window location, per-window capture (covered windows included), pointer and keyboard input after `requestPermissions({ ids: ['gnomeShell'] })` shows the Shell's dialog: clicks and drags are pressed only after the extension finds the target at the point in the same call, keys and text only while the target is the focus window, and text reaches text-input clients as any Unicode. Element points start at the window's client surface (including client-side shadows). On KDE Plasma 6, `open-computer-use install-kde-integration` authorizes the helper for KWin's `ScreenShot2` and `fake_input` through a `.desktop` file, without a new login: KWin scripts locate windows, covered windows are captured, clicks and drags are pressed only once the cursor is at the point and the target is the topmost window there (panels and notifications included), and keys and text go only to the active target; text the keyboard layout lacks is refused before sending. Without these integrations, GNOME and KDE use the RemoteDesktop portal and libei after `requestPermissions({ ids: ['remoteDesktop'] })`, which shows the system dialog; the observed window must be active over AT-SPI before each key and characters the keyboard layout lacks are refused before sending. On Sway and Hyprland, pointer clicks and `drag` use the wlroots virtual pointer with the same `allowGlobalInput` gate: the target window must be visible and contain the point (coordinates are relative to its logical rectangle from the compositor's IPC), the pointer moves first, and buttons are pressed only after the compositor reports the target as the focused window (focus follows the mouse); otherwise the action is refused with effect `none`. Surfaces that never take focus, such as panels and notifications, cannot be detected this way. Screenshots of native Wayland windows come from the compositor on Sway (screen copy of the window's region, refused while floating windows overlap it) and Hyprland (toplevel export), scaled to the window's logical size so screenshot coordinates match pointer coordinates. Other Wayland compositors, and GNOME without the extension, report pointer input and capture as unsupported or unavailable. `getPermissionStatus` reports `gnomeShell` on GNOME (`unavailable` with `systemSettings` until the extension runs, then `notDetermined`, `granted` or `denied`), `kdeIntegration` on KDE (`granted` once installed, otherwise `unavailable` with `systemSettings`; requesting it shows nothing) and `remoteDesktop` only in portal sessions; a declined dialog is reported as `denied`. Availability reflects platform dependencies and permissions. Windows supports window-relative coordinate clicks, multiple/right/middle clicks, directed drag/scroll/key/text input and UIA value/secondary actions. It revalidates the observed window bounds and native element identity before execution. Windows uses the shared PowerShell tree renderer and action dispatcher while retaining window-specific capture; it does not substitute a screen-region image for a background window. macOS and Linux Wayland implement explicit `requestPermissions`; Windows and Linux X11 do not. macOS queries accessibility and screen-capture preflight without prompting, reporting `unknown` when not granted. Windows and Linux X11 return an empty permission list because they have no OS permission flow, not because host authorization is implied. `listApps` only lists applications whose accessibility identity can be read; Linux reports each registered application it could not read on stderr and fails with `TARGET_UNAVAILABLE` when none could be read, so an unreadable desktop is never reported as an empty one. Linux X11 capture accepts both plain depth-24 windows and the ARGB depth-32 windows that compositing clients map.

On macOS, `requestPermissions` reuses the native drag-to-add onboarding window for the requested IDs. Its response remains pending until an accepted drag, completion or user dismissal and reports actual preflight state. Drag acceptance ends the UI interaction but never implies an OS grant; the host rechecks the full permission list in a new session. Cancellation and owner EOF close all onboarding windows and monitors before terminal acknowledgement. The SDK client defaults this interactive call to a five-minute deadline; other calls retain thirty seconds. Hosts must await the request before closing its session, then use a fresh session to observe grants that require process restart.

Native framing limits headers to 8 KiB and bodies to 64 MiB; the ordinary execution queue is bounded at 64, with room for up to 64 additional stop requests and 128 pending responses. Request cleanup has a one-second deadline. Shutdown waits for output with a bounded deadline; failure never produces a successful cleanup acknowledgement. A semantic action already dispatched to the OS must settle or fail as uncertain; cancellation does not roll it back. Unresponsive platform calls can cause an unconfirmed close rather than a false cleanup acknowledgement. Windows directed key/button sequences release input in `finally` blocks; repeated input checks cancellation. Killing an unresponsive worker still yields unconfirmed cleanup.

Validate parameters on the native side too. The client validates requests and domain results, but TypeScript types are not an execution boundary. The native service produces structured elements and capture states, with truncation flags; it must not reconstruct these fields from MCP display text. A runtime may add `tree.text`, its own rendered outline whose line prefixes are element IDs. Screenshots are base64 PNG on the wire and decoded to bytes by the SDK.

Native code owns app/window/element IDs and snapshot validity. IDs must not refer to another client or a restarted process. Re-observation or an action that may change the target invalidates the previous snapshot for that target. Native code revalidates process/window/element identity and action support before execution. Windows coordinates refer to the observed window, and out-of-window points are rejected before dispatch. On Linux a failed semantic action never falls back to pointer input; coordinates refer to the observed X window as on Windows.

Every snapshot reports `inputChannel`, so a caller can plan the action instead of discovering the channel by
attempting input: `{"kind": "accessibility"}` means the platform accessibility tree and window messages,
`{"kind": "page", "page": "<title>"}` means text and keys for that window go through the Chrome DevTools
Protocol (`Input.insertText` / `Input.dispatchKeyEvent`) to the named page target, and an optional `reason`
explains why input is unavailable. The channel is resolved while observing the window; a page channel that
stops working is reported as a delivery failure with effect `possible`, never retried through another channel.

`activation: 'never'` and `allowGlobalInput: false` are defaults sent by the SDK. Native code must honor them or report a structured failure. Host authorization is additional; these input flags do not establish permission to control a target.

## Application control sessions

Version 2 requires an explicit `appSessionId` on every observation and action and
returns it in each snapshot. Version 1 helpers fail initialization rather than
accepting unscoped requests. Rebuild both the SDK and native helper, then restart
the host when updating a local link.

`openAppSession({ appId })` binds a discovered application instance. Reopening an
active target returns its existing context without invalidating snapshots. A
stopping context cannot be reopened until it settles. After a confirmed stop,
explicit opening creates a fresh ID; old IDs and snapshots cannot be reused.
The host must enforce user authorization before opening a new context or runtime.

`listAppSessions()` returns `active`, `stopping` and `stopped` contexts on the
control channel, independently of the desktop queue. `stopAppSession` marks the
context stopping and cancels its active request as soon as the reader receives
it. Queued and new requests for that context cannot start. Cleanup waits for the
active backend call to settle, then drops its snapshots and native references;
only then does it acknowledge the matching ID and `cleanup: complete`.
A dispatched stop is irreversible even if its request is cancelled. Repeating a
stop is safe, and other app contexts remain usable. No target application is quit.

The `windowSelection` capability exposes `listWindows({ appSessionId })` on
macOS, Windows, and Linux. Pass a listed ID to `getAppState({ appSessionId, windowId })`.
macOS uses the existing native window IDs from the bound application. Windows and
Linux scope IDs to the app session, reject unavailable or foreign window IDs with
`TARGET_UNAVAILABLE` and effect `none`, and refresh the input snapshot's window
after an action. Without an ID, Windows retains the discovered window while
eligible and falls back to another candidate. Linux selects the active or showing
AT-SPI window, with the existing first-window fallback. On Linux, equal titles
do not affect accessibility selection. Screenshot and global input require a
unique match to the same window in the display backend.

A one-second cleanup deadline produces `CLEANUP_FAILED` and leaves the context
stopping if native work has not settled. The runtime disables desktop operations;
the SDK reports `cleanup: unconfirmed` and closes the connection. Completion may
win cancellation, and an already dispatched semantic action is never rolled back.
macOS rechecks cancellation and Accessibility access at input checkpoints,
including window activation, each process-directed text chunk, chord press
and drag step.
It also checks a known AX focus before each text chunk. Lost focus during
dispatch returns `STALE_SNAPSHOT` with effect `possible`. Each pressed key
or button owns a prepared release on its original channel. Cancellation
does not suppress releases or synthetic focus restoration. Posting a release
does not prove that the application consumed it. Failed synthetic focus
restoration takes precedence over cancellation or timeout and prevents
successful stop and shutdown acknowledgements.

Windows directed input is released before acknowledgement; an interrupted partial
action retains an uncertain effect and is never automatically replayed.

The native registry isolates contexts within one runtime. Cross-task app ownership,
Tray controls and the user-stop latch belong to the Cherry host and are still
pending. An app disappearing from `listApps()` retires its contexts; execution also
revalidates native process/window/element identity. Continuous window/exit tracking
is part of the later overlay integration.

### In-process coordination

The [optional SDK coordinator](../packages/sdk/README.md#coordinating-private-clients)
uses application identities, shared window identities, `getWindowInventory` and
request cancellation. Each runtime keeps its private session. The host links
only clients on one desktop. Peer reports stay in the host process.
The coordinator merges explicit native pointer reports for the same window
and marks mixed sources unknown. Attaching alone installs no listener.

## Cancellation, errors and shutdown

The input loop must continue reading while an action runs. Serialize desktop operations within the connection; process `$/cancelRequest`, app-stop/state requests and `shutdown` independently of the action queue. Cancellation params contain the original request ID. A cancelled queued operation must not start. Send exactly one terminal response for the original request, after cancellation has reached the platform input/bridge and released its input state.

Domain JSON-RPC errors carry `error.data` matching `ErrorData`: a stable domain code and `effect`. Do not infer domain codes from a message string. `effect: 'none'` means no action effect, `possible` means an effect cannot be ruled out, and `applied` means execution is confirmed. A confirmed action with failed post-action capture returns `ActionResult` with unavailable observation rather than an action error. A completion racing cancellation may return the completed result.

`shutdown` stops accepting work, cancels/settles outstanding requests, releases input/overlay resources, and terminates owned helpers. Only then reply with the matching session ID and `cleanup: 'complete'`, flush stdout, and exit with code 0. Never terminate another host's helper. EOF and startup failures also require native cleanup; the client cannot prove cleanup merely by killing a proxy.

The client waits two seconds for cancellation confirmation and uses bounded shutdown/exit waits. Failure to confirm causes local process termination and an unconfirmed-cleanup error, never a successful close. The client never automatically reconnects or replays an action.

## Implementation libraries

Framing uses [vscode-jsonrpc stream readers/writers](https://github.com/microsoft/vscode-languageserver-node/blob/main/jsonrpc/README.md); request correlation uses [json-rpc-2.0](https://github.com/shogowada/json-rpc-2.0). The `vscode-jsonrpc` 9.0.2 connection wrapper produced an unhandled rejection on process-start write failure during testing, so it is not used for client request management. No global unhandled-rejection handler is installed.

Wire declarations are generated with `json-schema-to-typescript`; [Ajv standalone](https://ajv.js.org/standalone.html) validators are bundled into the SDK. Native framing/decoding use Swift Foundation and the Go standard library. The [shared Go server](../packages/runtime-go/README.md) owns Windows/Linux request lifecycle; Swift uses `SDKTransport` and `SDKSession`.

## Native verification

Build the SDK with `npm run sdk:build`, build the target runtime, then run `node --test protocol/native.test.mjs`. Set `COMPUTER_USE_RUNTIME_PATH` to a complete macOS `.app` or Windows/Linux executable. Defaults are `dist/Cherry Computer Use (Dev).app` and `dist/native/open-computer-use[.exe]` respectively.

The [native contract tests](native.test.mjs) consume the public SDK and validate raw replies against the same schema. They run without a desktop bus or fixture and cover isolated sessions, ownership, parameter rejection, fragmented UTF-8 frames, EOF, malformed input and macOS agent exit after proxy death. Swift/Go unit tests exercise blocked requests, queued cancellation and cleanup failures. Passing lifecycle tests alone does not establish desktop actions, platform npm packages or Electron packaging.

[desktop.test.mjs](desktop.test.mjs) drives a real counter fixture through two SDK sessions: structured hierarchy, PNG bytes, `Count: 0 → 1 → 2`, foreign IDs, used snapshots, external UI changes, truncation, confirmed app stop, reopening with a fresh identity on the same runtime and independent close. Application discovery belongs to this desktop suite, not the headless lifecycle suite. Set `COMPUTER_USE_FIXTURE_APP` to the exact fixture name and `COMPUTER_USE_REQUIRE_SCREENSHOT=1` to require capture; otherwise the desktop test is skipped. See [fixture instructions](fixtures/README.md).

The previous desktop slice passed on Windows 11 ARM64 (Parallels) and Linux ARM64 X11 (Python-free Docker). The v2 app-session slice has been rerun on Linux X11 and the Windows x64 CI runner (`windows-2025`), including confirmed app stop and continued control in a second runtime. Windows CI also passed native framing/lifecycle and worker/descendant cleanup under cancellation and owner death. Windows ARM64 builds with v2; its local desktop rerun is pending after Parallels execution problems. macOS also passed the signed app-agent test below with a real AppKit window, decoded PNG/JPEG/WebP images and Unicode input readback. Cross-Space and Locked Use acceptance remain separate. Other Windows environments, Wayland, platform tarballs and Electron remain separate verification work.

## macOS signed desktop acceptance

After building the SDK and granting the signed helper Accessibility and Screen
Recording, run from the repository root:

```sh
OPEN_COMPUTER_USE_RUN_SDK_DESKTOP_LIVE_TEST=1 OPEN_COMPUTER_USE_VISUAL_CURSOR=0 \
  node --test protocol/macos-desktop-live.test.mjs
```

This opt-in test defaults to `dist/Cherry Computer Use.app`; override
`COMPUTER_USE_RUNTIME_PATH` to test another complete bundle. It compiles an isolated
AppKit fixture, checks permissions inside the task's app agent, captures and decodes
three image formats with a size limit, queries and selects text, types Chinese and
an emoji, and verifies the selection and text through the fixture's own state.
Separate fixture processes exercise same-title windows, a closed target, and
an NSSearchField identified by a child button. The tests change both fields
between pages and require the original values on continuation. They check that
ambiguous or incomplete matches cannot authorize writes. A separate submission
fixture counts clicks and distinguishes field echo, an applied filter, and
results that finish loading later. A partial-write fixture confirms targeted
pointer delivery, a single truncated write and refusal of subsequent writes.
App stop and runtime
close must leave the target running. Cross-Space capture, a specific capture
fallback, Locked Use and actual Mail submission need separate verification.

## Windows engine regression

`windows-desktop.test.mjs` with `COMPUTER_USE_WINDOWS_ACTION_FIXTURE` targets the
[Windows actions fixture](fixtures/windows-actions.ps1). It covers a Chinese UIA
toggle, secondary actions, Unicode value/text editing, window-directed keys,
scrolling, drag and coordinate/multiple clicks. The bridge Go tests force CP936
input before invoking the production worker and require malformed JSON to return
`INVALID_ARGUMENT` with `effect: none`. Shared Go tests verify that such a rejection
leaves discovery and subsequent actions usable; unknown effects still close desktop
operations. This fixture does not establish support for every Chromium application
or GPU screenshot correctness.

The fixture focuses its editor on startup, exposes a "Focus editor" button for
explicit setup before keyboard input, and counts key releases on that child HWND.
Posting a key only to the top-level form must not satisfy the
keyboard assertion; pointer and wheel counters remain on the form.

## Explicit observation boundary (unreleased)

`perform` returns only a completed receipt with the requested app session ID. It never performs post-action capture. Element and coordinate snapshots are consumed; only keyboard operations can reuse the last target snapshot through `perform`. Explicit re-observation, input failure or app stop clears that retained target. Native validation still runs before every input; macOS compares focused-window identity and, when known, the focused AX control. A successful `perform` selection or value write binds the next keyboard action to its backing AX element. Clicks can change focus, so macOS samples the resulting control within the target window. For an established AX target, a mismatch or loss of readable focus consumes the target and returns `STALE_SNAPSHOT` with effect `none`. Each real-app input also checks Accessibility access and desktop availability before dispatch. Existing `act` keeps its observation response.

`resolveApp` resolves one application, rejecting ambiguity. macOS uses installed bundles and NSWorkspace background launch; Windows uses AppsFolder/AUMIDs or canonical executables; Linux uses XDG desktop entries, launched through D-Bus activation or their Exec command. Windows/Linux may activate the app according to desktop policy. `resolveAppIdentity` has no launch effect; the host checks its stable identity and passes `expectedIdentity`, which the backend revalidates before dispatch. Launch waits for a matching accessible window. Cancellation or failure after dispatch reports a possible effect, never a guarantee that no app launched. Host authorization remains mandatory before launch and control. Legacy CLI/MCP launch policy is unchanged.

`resolveApp({ query, launch: false })` only resolves running targets. Hosts use this when reacquiring a persistent handle so a read cannot silently relaunch an application closed by the user. Explicit binding defaults to allowing launch on supported platforms.

`getAppState({ appSessionId, includeScreenshot: false })` collects AX state without calling the native screenshot backend on macOS, Windows or Linux. Omitted/true preserves capture. A skipped screenshot reports `CAPTURE_NOT_REQUESTED`, not a permission failure. Coordinate input requires a screenshot-enabled observation; semantic input and keyboard targeting remain available. This option requires the matching unreleased SDK/native build.


## Host presentation queries

`getAppIcon({ identity })` is a read-only SDK request outside app control sessions.
`AppIconResult` is either `available` with a 64×64 PNG (base64 bounded to 65,536
characters), or `unavailable`. macOS resolves the installed bundle by identity
without launching it. Windows reads executable, AppsFolder, and hidden packaged app
icons through the Shell. Hosted Windows apps can use the app identity from the
window's Shell property store. An executable without an icon resource can use its
registered shortcut or Windows UI resource. `resolveAppIdentity` can return a presentation-only
`win32:shell:` identity for an AppsFolder entry. `resolveApp` uses launchable identities.
Linux reads the desktop entry Icon through GTK 3/GdkPixbuf, including theme icons
and SVG. Missing libraries or icons report unavailable.
It does not change MCP tool results, app descriptors, snapshots or action receipts.

Linux running applications without a matching desktop entry expose a canonical
`linux:exe:` identity for presentation. Icon queries first read the executable's
X11/Xwayland window icon, then try its lowercase executable name in the installed
GTK icon theme. These identities do not resolve an installed launch target.
Native Wayland applications need a matching desktop entry or theme icon; unreadable
executables and applications with no icon remain unavailable.
