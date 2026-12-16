# @cherrystudio/computer-use

TypeScript client for the Cherry Computer Use native runtime, for Node 24+ and Electron's main process.

**Status: private native app control sessions are implemented on all three platforms.**
macOS adapts its existing engine for eight actions, including `selectText`; Windows supports the original seven actions. Windows uses
UI Automation and window-directed messages, including coordinate clicks; it never
falls back to global input. Linux supports discovery, observation and semantic
element actions: left click, secondary actions, `setValue`, and `typeText` into the
one focused editable field. On X11, pointer clicks, drag, key presses, page scrolling
and typing without a focused field use global input and require
`allowGlobalInput: true`; keys need the target window to have focus. On Wayland, key
presses, page scrolling and typing without a focused field need
`allowGlobalInput: true`. wlroots compositors such as Sway and Hyprland use a
virtual keyboard with no dialog, can type any character, and require the
compositor to report the target as the focused window. On Sway and Hyprland,
screenshots and pointer input also work for native Wayland windows: the pointer moves
first and a button is pressed only when the compositor then reports the target as
the focused window, which needs focus to follow the mouse (the default). On GNOME,
screenshots, pointer and keyboard input go through the Cherry Computer Use Shell
extension: the user runs `open-computer-use install-gnome-extension` and logs in
again, then `requestPermissions({ ids: ['gnomeShell'] })` shows the Shell's dialog.
The extension captures covered windows, clicks only when the target owns the point,
sends keys only to the focus window, and types any Unicode into text-input clients.
On KDE Plasma 6, `open-computer-use install-kde-integration` authorizes the runtime's
helper for KWin window capture and input (no new login; the `kdeIntegration`
permission reports it): clicks are pressed only once the cursor is at the point and
the target is topmost there, keys only while the target is active, and text the
keyboard layout lacks is refused unless it goes into a focused text field.
Without them, GNOME and KDE keys go through the RemoteDesktop portal (`remoteDesktop`
permission); the target window must be active and characters the keyboard layout
lacks are refused, and capture and pointer input are unavailable. Query capabilities and element actions before
acting. Windows message delivery does not guarantee that every application accepts
background input; GPU window capture remains limited.
macOS supports explicit permission requests. SDK 0.1.1 includes matching native
packages; the Windows engine adapter changes require a subsequent SDK/native release.


## Development

From the repository root:

```sh
npm install
npm run sdk:check
npm run sdk:test
npm run sdk:build
```

CI can reuse a completed build with `npm run test:built --workspace @cherrystudio/computer-use`. Run this through npm so the tarball consumer test receives `npm_execpath`; it does not rebuild `dist/`.

`protocol/schema.json` generates TypeScript wire types and standalone validators during the build. Generated files are ignored; edit the schema and rebuild. `dist/` contains ESM, CJS and their type declarations. The tarball test installs the built package into an isolated consumer and checks both module formats and TypeScript resolution.

## API

Install with `npm install @cherrystudio/computer-use` (Node 24+, optional dependencies enabled). The native-distribution patch installs the matching helper automatically. SDK 0.1.0 still requires an explicit locally built `runtimePath`:

```ts
import { ComputerUse } from '@cherrystudio/computer-use'

const computer = await ComputerUse.start()
try {
  const capabilities = await computer.getCapabilities()
  const permissions = await computer.getPermissionStatus()
} finally {
  await computer.close()
}
```

macOS permission queries use non-interactive preflight under the private app agent's identity. Windows and Linux X11 return an empty permission list because they have no OS permission flow; this does not imply authorization. Linux Wayland reports `remoteDesktop`, and `requestPermissions({ ids: ['remoteDesktop'] })` shows the RemoteDesktop portal dialog, resolving to `granted` or `denied`; cancelling returns early but cannot close the dialog. `requestPermissions` is unsupported on Windows and Linux X11. On macOS, an explicit request validates all IDs before interaction and opens the existing native onboarding window with a draggable helper app tile beside System Settings. The request stays pending until a drag is accepted, the requested permissions are observed as granted, or the user selects **Done** or closes the window. An accepted drag ends this interaction even if macOS still needs confirmation; recheck and request any remaining permissions in a new session. It returns observed preflight state, not a promise of approval; dismissing without granting is allowed. Cancellation closes the onboarding window and drag panel before acknowledging cleanup. Windows requires Windows PowerShell and an interactive desktop; Linux uses Go directly with the desktop AT-SPI D-Bus service and X11 for capture, without Python or cgo.

For permission onboarding, keep the client alive while awaiting `requestPermissions`, then close it in `finally`. Query again with a fresh client after onboarding ends, because macOS can cache grants in the old process. The SDK window does not relaunch or terminate the protocol process; the host owns that lifecycle. Keep the signed helper bundle identity stable; the host’s own permissions do not substitute for helper grants.

The following example targets the repository's counter fixture. Choose an authorized target in the host and keep one client for a control task, across multiple tool calls:

```ts
import { ComputerUse } from '@cherrystudio/computer-use'

const computer = await ComputerUse.start()
try {
  const apps = await computer.listApps()
  const app = apps.find(app => app.name === 'CherrySDKFixture')
  if (!app) throw new Error('Start the counter fixture first')

  const session = await computer.openAppSession({ appId: app.id }, { signal })
  const state = await computer.getAppState({ appSessionId: session.id }, { signal })
  if (state.tree.status === 'available') {
    const element = state.tree.elements.find(element => element.name === 'Count: 0' && element.actions.includes('click'))
    if (element) {
      const result = await computer.act({
        type: 'click', appSessionId: session.id, snapshotId: state.id, elementId: element.id
      }, { signal })
      // Inspect result.observation before choosing another action.
    }
  }
} finally {
  await computer.close()
}
```

- `ComputerUse.start(options?, callOptions?)`: explicitly resolve, launch and initialize a private runtime. Importing the package does not start a process or request permissions.
- `getCapabilities()` / `getPermissionStatus()`: query implemented capabilities and OS permission state. They do not replace the host's user authorization.
- `requestPermissions({ ids })`: explicit OS permission flow for macOS `accessibility` and `screenRecording`, and Linux Wayland `remoteDesktop`; unsupported on Windows and Linux X11.
- `listApps()` / `openAppSession({ appId })`: discover targets and create per-app control contexts. Opening an active target reuses its context. App IDs identify the running process and stay valid across runtime restarts until it exits.
- `listAppSessions()`: query native control status (`active`, `stopping`, `stopped`) independently of queued desktop work.
- `stopAppSession({ appSessionId })`: block new/queued work for that context, cancel its active request, and wait for native cleanup. It does not quit the app or close other contexts.
- `getAppState({ appSessionId })`: obtain structured observations for an active app context. Observation defaults to `activation: 'never'`; unsupported constraints must be rejected by native code.
- `act(action)`: the contract includes `click`, `performSecondaryAction`, `scroll`, `drag`, `typeText`, `pressKey`, `setValue`, or macOS `selectText`. Supported actions are reported per platform and element. All actions reference an `appSessionId` and its `snapshotId`. Click takes either `elementId` or `x/y`; coordinates refer to returned screenshot pixels. `allowGlobalInput` defaults to `false` and is a native execution constraint, not proof of host authorization.
- `onClosed(listener)`: final cleanup status; returns an unsubscribe function. A late subscriber immediately receives the final event.
- `close()`: idempotent; cancel pending requests, require the owning runtime's cleanup acknowledgement, and wait for its process to exit.

`Snapshot.tree` and `Snapshot.screenshot` independently report `available` or `unavailable`. Available trees include elements and truncation reasons. Available screenshots contain `image.data: Uint8Array`, the actual PNG/JPEG/WebP MIME type and dimensions (Windows/Linux currently return PNG). Capture must identify one application window; ambiguous mappings return unavailable, with no whole-screen fallback. Element bounds are not exposed in this slice. Model-specific text/image blocks belong in the host adapter.

Protocol v2 requires matching rebuilt SDK/runtime artifacts; restart a running host after updating local links. Old unscoped observation/action calls are rejected. The SDK validates that snapshots and stop acknowledgements belong to the requested app session.

Stopping is irreversible once dispatched, including if the caller cancels the stop request. Repeating a stop is safe; explicitly reopening a stopped target creates a fresh ID. The host must retain the user's stop decision and prevent tools/scripts from automatically reopening the app or recreating the runtime. That Cherry host policy, Tray UI and per-app cursor feedback remain pending.

## Targeted queries and task protection (unreleased)

On macOS, Windows, and Linux, `listWindows({ appSessionId })` lists eligible
windows without activating them. Pass a returned ID to
`getAppState({ appSessionId, windowId })` to observe that window, and use the
returned snapshot for actions. Check the `windowSelection` capability with
older runtimes. On Linux, same-title windows can still be observed and operated
through accessibility, but screenshot and global input require a unique display match.

`query({ appSessionId, text?, role?, exact?, limit?, maxNodes?, windowId? })` is
available on macOS. Provide text or role; defaults are 20 matches and 500 visited
nodes, with maxima of 100 and 5000. Matches are in `result.snapshot.tree.elements`;
use that snapshot's ID for the next action. `truncated`, `stopReason` and
`visitedNodes` distinguish an exhausted budget from a complete search. A new query
or observation invalidates earlier element references. Query does not capture an image.

`act` and `perform` accept macOS `selectText`, with `elementId`, `text`, optional
`prefix` / `suffix`, and `selection: 'text' | 'cursor_before' | 'cursor_after'`.
Native code verifies the resulting selection and rejects ambiguous or secure fields.

All platforms accept `includeAX` and `includeScreenshot` on `getAppState`. Both
default to true; at least one must remain true. Skipped channels are not collected
and report `OBSERVATION_NOT_REQUESTED` or `CAPTURE_NOT_REQUESTED`. Screenshot-only
observations cannot reuse old element references. macOS additionally accepts
`screenshot: { format: 'png' | 'jpeg' | 'webp', maxDimension?, jpegQuality? }`;
WebP is lossless and `jpegQuality` affects only JPEG. SDK observations use explicit
options rather than the CLI's user configuration file.

All three runtimes can target a native `windowId`. On macOS keyboard actions accept
`keyMethod: 'auto' | 'skyKey'`: auto preserves the existing CDP-first routing;
skyKey explicitly targets background windows. Delivery failures never silently
switch to global input or replay an uncertain action.

`ComputerUse.start({ taskOptions: { virtualDisplay: true, lockedUse: true } })`
enables either optional resource for this task; both default to false. With virtual
displays enabled, `getAppState({ appSessionId, windowPlacement: 'agentDisplay' })`
parks the target window; `restore` returns it and `keep` leaves it in place.
Stopping an app restores its windows. Closing the task releases all its resources
and waits for protection cleanup. A failed restoration or unconfirmed relock is
`CLEANUP_FAILED`, never a successful close.

Locked Use also requires explicitly installed and validated, Developer ID-signed Cherry
system components. Starting a task does not install them. Windows/Linux reject these
macOS-only options with `UNSUPPORTED_CAPABILITY`. Query `getCapabilities()` first.
The optional `configureTask` extension keeps protocol version 2; callers without
`taskOptions` do not send it. Use matching SDK/native artifacts for new features.
See [component packaging, configuration and validation boundaries](../../docs/design-docs/upstream-desktop-capabilities.md).

### Waiting for a gap in desktop input

A host can enable this at startup on macOS, Windows and Linux X11 with the
MIT-SCREEN-SAVER extension. Windows checks activity in the current session.
Wayland rejects the option even when XWayland is running. Startup fails if
the runtime cannot confirm support.

```ts
const computer = await ComputerUse.start({
  taskOptions: { inputGap: { quietMs: 500, maxWaitMs: 2000 } }
})
```

Both values are integer milliseconds. `quietMs` (1–5000) specifies the required
quiet interval. `maxWaitMs` (0–10000) limits waiting for it. Zero checks
immediately. The call timeout still applies.

This covers actions, potential launches, permission prompts and observations
that allow activation or move windows. A waiting request lets background
reads, cancellation, stop and close proceed. A fresh observation can retire a
waiting action's snapshot. A second disruptive request fails with
`TARGET_UNAVAILABLE`. Continuous activity returns `USER_ACTIVE`. A locked macOS
console or an invalid sample returns `INPUT_ACTIVITY_UNKNOWN`.
Both activity errors have effect `none`. Recheck authorization and observe
again before deciding whether to act.

Desktop idle counters may include synthetic events.
This check cannot identify a user or window and sends no event data to the
host. It runs before dispatch. For interruption during input, see
[coordinating private clients](#coordinating-private-clients).

## Cancellation and failures

Calls accept `signal` and `timeoutMs` (default 30 seconds, except `requestPermissions`, which allows 5 minutes for human interaction). An explicit `timeoutMs` overrides either default. Cancellation sends `$/cancelRequest` and waits up to two additional seconds for the original request's terminal response, or 15 seconds when Locked Use or a virtual display is explicitly enabled for the task. A confirmed completed action can win a cancellation race and is returned as completed. If cancellation cannot be confirmed, the client becomes unusable and starts closing.

`ComputerUseError` includes `code`, `effect` (`none`, `possible`, `applied`) and, when relevant, `cleanup`. An action that completed but whose subsequent observation failed returns `status: 'completed'` with `observation.status: 'unavailable'`. Neither that result nor an uncertain error causes automatic retry. Unconfirmed app cleanup returns `CLEANUP_FAILED` with `cleanup: unconfirmed`, disables further calls and closes the connection. Outside a confirmed app stop, an uncertain native action can disable desktop operations in that session. Close it before starting a new task.

On macOS, stopping an app session interrupts ongoing event sequences at the
next input check. The runtime posts matching releases for held inputs before
acknowledging the stop. A cancelled action can report `effect: 'possible'`
even after releases. A successful app stop retires that context and leaves
other apps available. A request abort during input can disable the whole
desktop session. If the runtime explicitly reports `CLEANUP_FAILED`, that
error takes precedence over a concurrent abort or timeout.

Normal shutdown confirms both the session ID and `cleanup: 'complete'`, then requires exit code 0. Failed cleanup force-terminates the directly owned process, rejects `close()` with `CLEANUP_FAILED`, and reports `cleanup: 'unconfirmed'`. Killing a proxy cannot prove that a native helper released its resources. The native implementation must enforce owner-disconnect cleanup.

After an unexpected disconnection, await `close()` to finish local process cleanup. Closing or closed clients reject new calls with `CLOSED`; there is no reconnect, replay or snapshot restoration.

## Runtime discovery and distribution

An explicit `runtimePath` is a complete `.app` bundle on macOS, or an executable on Windows/Linux. Paths may contain spaces. The SDK uses no shell and launches `serve --stdio --session-id <uuid>`. The macOS bundle's executable must be `Contents/MacOS/OpenComputerUse`.

Without an explicit path, the resolver expects `@cherrystudio/computer-use-{darwin|win32|linux}-{arm64|x64}` at the exact SDK package version. Each package must expose `package.json` and contain:

- macOS: `runtime/Cherry Computer Use.app/Contents/MacOS/OpenComputerUse` within its complete app bundle.
- Windows: `runtime/open-computer-use.exe`.
- Linux: `runtime/open-computer-use`.

The SDK pins all six platform packages to its exact version with `optionalDependencies`; npm selects the matching OS/CPU. Platform packages contain the native helper and no npm CLI or install scripts. macOS release helpers are Developer ID signed and notarized. Missing packages (including installs with `--omit=optional`) raise `RUNTIME_NOT_FOUND`; there is no PATH lookup or network installation at runtime. Electron hosts must package the helper outside ASAR and supply its resource path when necessary. Signed notarization and Electron packaging are separate acceptance checks.

Code Mode is optional and deferred. Ordinary tools and a future script facade can consume the same client; the SDK contains no interpreter, model SDK or Agent session storage.

## Cherry 发布身份

SDK 包名保持 `@cherrystudio/computer-use`。macOS helper 改为 `Cherry Computer Use.app`（`com.cherryai.cherrystudio.computer-use`），开发版为 `Cherry Computer Use (Dev).app`（`.dev`）。嵌入或显式 `runtimePath` 要更新路径，并重新授予新 Bundle ID 系统权限。CLI/native workspace `@cherrystudio/computer-use-cli` 暂不发布，可在本地构建制品；SDK 平台包随 SDK 同版本交付，自动发现后端；0.1.0 仍需显式指定 runtime。版本与签名、公证流程见 [发布指南](../../docs/releases/RELEASE_GUIDE.md)。

## Persistent automation additions (unreleased)

- `resolveApp({ query })` resolves an unambiguous application name or runtime ID. Matching native builds can also launch installed applications: macOS bundles, Windows AppsFolder applications/executable paths, and Linux XDG desktop entries (D-Bus activation or Exec; no GIO tools required). Resolve first, then open an owned app session. Launch waits for a matching accessible window; obtain a fresh observation before input. Windows/Linux desktop policy may activate the launched application.
- `perform(action)` validates and executes the same `Action` input as `act`, returning `{ status: 'completed', appSessionId }` without capturing another observation. This receipt confirms input dispatch, not the user's task outcome.
- Every action consumes element/coordinate refs. Only `typeText`/`pressKey` through `perform` can reuse the last target snapshot ID, with native target validation. An explicit observation replaces that keyboard target; errors require fresh observation. A different app/window cannot inherit the target.
- `act` retains its existing action-plus-observation behavior. New methods require matching rebuilt SDK/native artifacts. There is no automatic fallback or retry after an uncertain action.

The host owns app selection authorization, persistent proxies, output delivery and permission revocation. These additions do not expose MCP or a JavaScript runtime in the SDK.

`resolveApp({ query, launch: false })` only resolves running targets. Hosts use this when reacquiring a persistent handle so a read cannot silently relaunch an application closed by the user. Explicit binding defaults to allowing launch on supported platforms.

`getAppState({ appSessionId, includeScreenshot: false })` collects AX state without calling the native screenshot backend on macOS, Windows or Linux. Omitted/true preserves capture. A skipped screenshot reports `CAPTURE_NOT_REQUESTED`, not a permission failure. Coordinate input requires a screenshot-enabled observation; semantic input and keyboard targeting remain available. This option requires the matching unreleased SDK/native build.

On macOS, SDK `typeText` sends keyboard text to the validated application PID, including keyboard-driven controls without an editable AX field. It does not replace an AX value or activate the application. Each complete grapheme is sent separately; newline sends Return. `setValue` remains the explicit editable-control value operation. The legacy MCP text-field path and other platforms retain their own input restrictions.

### Authorizing application launch

`resolveAppIdentity({ query })` resolves an installed application without launching
or activating it. It returns a stable `id`, display `name`, and canonical `query`.
macOS accepts bundle names/IDs/paths; Windows accepts AppsFolder names/AUMIDs and
executable names/paths; Linux accepts desktop names/IDs/paths. Authorize identity in the
host before calling `resolveApp({ query, expectedIdentity: id, launch: true })`.
The runtime checks `expectedIdentity` before launch; a changed identity fails
without launching. Running `AppInfo` and app sessions include the same optional
`identity`; their opaque `id` is still only a runtime control reference.

`launch: false` limits resolution to running applications.
Host stop decisions remain host-owned and must be checked before effects.

On macOS, text elements advertise `setValue` only when their AX value is writable.
A display-only browser address bar may need a click followed by a fresh observation
to reveal the editable field. Use that field's new element ID, verify its value
before Return, and verify the destination afterward. A set-value preflight rejection
has `effect: none` and permits a fresh observation in the same session; failures
after a write is attempted remain uncertain. Screenshot coordinates are converted
to window points once before AX hit testing.
`launch: false` retains its running-only semantics, including installed aliases of
an already running application. Older Windows/Linux runtimes reject installed
identity resolution with `UNSUPPORTED_CAPABILITY`; rebuild/package matching native
artifacts to enable launch. Host stop decisions remain host-owned and must be
checked before effects.

Windows packaged identities use AUMIDs; desktop identities use canonical executable
paths. App launches use the Windows Shell/application activation APIs outside the
temporary UIA worker's kill-on-close Job Object. Linux identities use canonical
desktop file paths; XDG user overrides and localized names are respected. A Flatpak
launcher's identity names its installation's `active` deployment, so it survives
updates; Flatpak apps become resolvable by name once the session's `XDG_DATA_DIRS`
and D-Bus services include Flatpak exports, normally after logging in again. Launch
follows the Desktop Entry Specification on every desktop: `DBusActivatable` entries
receive `org.freedesktop.Application.Activate` on the session bus, falling back to
Exec only when no service is installed; other entries run their expanded Exec
(quoting, field codes, `Path`) detached from the runtime. Exec launches opt the
process into accessibility (`QT_LINUX_ACCESSIBILITY_ALWAYS_ON`, `GNOME_ACCESSIBILITY`,
`ACCESSIBILITY_ENABLED`), since Qt, Firefox and Chromium otherwise expose no tree
until assistive technology is enabled session-wide. Chromium and Electron programs,
recognised by Chromium's resource pack beside the program or inside an AppImage
(mounted read-only, without running its application), also receive
`--force-renderer-accessibility`, without which their page content stays hidden. Confined Snap applications
answer AT-SPI only to peers their AppArmor policy allows, such as an unconfined
host. Terminal entries are not launched. Discovery associates processes through the owner of an activatable
application's bus name, the processes this runtime launched (by PID and start
time), launch metadata, an AppImage's image path for processes running from its
mount, Flatpak application IDs or an unambiguous executable match. Unidentifiable or
ambiguous running targets are never selected by a guessed name after launch.

After dispatch, cancellation, missing accessibility or window timeout reports
`effect: possible`; do not replay launch automatically. These SDK additions do not
change the legacy CLI/MCP launch policy or authorize global input.


## Application icons for host UI

`client.getAppIcon({ identity })` reads presentation data independently of app control.
Pass the stable `AppInfo.identity` or the `id` from `resolveAppIdentity({ query })`. On macOS, Windows and Linux,
the native runtime reads the installed application's icon and returns
`{ status: 'available', icon: { mimeType: 'image/png', dataBase64 } }` with a 64×64 PNG.
An absent icon, blocked identity, or missing native image library returns `{ status: 'unavailable' }`.
The query never launches or activates the target, opens an app control session, or
adds icon bytes to `AppInfo`, snapshots, action results or MCP tool results. Hosts
should query lazily and cache by identity; this API is not intended as a model tool.

Windows reads executable and packaged app icons through the Shell, including packaged
apps hidden from the Start menu. Hosted windows such as Settings use their own
packaged app identity. When an executable lacks an icon resource, the runtime
can use its registered shortcut icon or a Windows UI resource. `resolveAppIdentity` can also return a
`win32:shell:` identity for an AppsFolder entry such as Control Panel or a shortcut
whose executable is missing. Use that identity for presentation queries.
Linux loads system GTK 3 and
GdkPixbuf dynamically (including installed SVG loaders), without Python or a build-time
GTK dependency; a headless process uses the hicolor fallback theme.

Linux running applications without a matching desktop entry expose a canonical
`linux:exe:` identity for presentation. Icon queries first read the executable's
X11/Xwayland window icon, then try its lowercase executable name in the installed
GTK icon theme. These identities do not resolve an installed launch target.
Native Wayland applications need a matching desktop entry or theme icon; unreadable
executables and applications with no icon remain unavailable.

## Window-bound controls (unreleased)

Check for the `getWindowInventory` capability before enumerating an active
application session. An absent or unsupported capability means the host must
avoid this workflow. The call reads up to 100 top-level windows without
bringing one forward or consuming an observation. The reported `complete`
flag covers only that enumeration. It can be false if a window was unreadable,
the window count changed or the budget expired. Titles may repeat. Select a native ID from an independently identified
window. Never assume the first window or a title alone is the target.
On Windows and Linux, window IDs are private to an app session. A separate
`coordinationId` lets cooperating clients correlate the same native window.
Only use `windowId` from the current session to address a window. Linux
refuses display operations when PID and title leave the window ambiguous.
The macOS runtime binds up to 1,024 distinct IDs per app session. If a
previously observed ID refers to a different AX window, the session retires
that ID and reports incomplete enumeration. After stopping the old session,
select the window again in a newly authorized session.

```ts
import { createLocator, type ComputerUseClient } from '@cherrystudio/computer-use'

async function editSearch(
  client: ComputerUseClient, appSessionId: string, windowId: string, value: string, signal: AbortSignal
) {
  const inventory = await client.getWindowInventory({ appSessionId }, { signal })
  if (!inventory.windows.some(window => window.id === windowId)) throw new Error('Window unavailable')
  const field = createLocator(client, { appSessionId, windowId }, {
    role: 'AXTextField', action: 'setValue',
    hasDescendant: { role: 'AXButton', name: '搜索' }
  })
  const receipt = await field.act({ type: 'setValue', value }, { signal })
  // A field readback alone cannot prove that a search was submitted.
  return receipt
}
```

- `createLocator` pins a selector to one window. Each new lookup takes an AX-only
  observation with activation disabled. On all three platforms, `queryControls` filters the
  bounded tree inside the runtime. It transmits only matching records and
  coverage information. A runtime with explicit window support but without
  this extension can still use SDK-side filtering for a fresh lookup.
  Permission failures, cancellation and stale cursors propagate to the caller.
  Native queries accept `maxTreeNodes` up to 5000, `maxTreeDepth` up to 256
  and the observation's `textLimit`. The Go drivers cap traversal at 128 levels. Direct `query` is macOS only.
- `find({ limit })` returns up to 20 matches by default (maximum 100), the
  snapshot ID, total observed match count, inspected count and incomplete
  reasons. Filters use exact equality and combine with AND. `hasAncestor`
  and `hasDescendant` each accept one non-nested control filter. The scope is
  the returned AX tree, which may omit off-screen or virtualized data.
- Continue with `find({ limit, cursor: page.nextCursor })` only when a cursor
  exists. Keep the same locator and limit. A continuation reads retained
  records from one observation. New observations, actions, a stopped session
  or a closed window invalidate the cursor. A non-empty `incomplete` means
  that even the last page cannot establish absence or uniqueness.
- `act` requires a complete, unambiguous match and an advertised element
  action (`click`, `setValue`, `selectText` or `performSecondaryAction`).
  It issues at most one write, preserves the normal action receipt and adds
  `assessment.outcome`. Only a fresh, unambiguous, same-window `setValue`
  readback can be `confirmed`. Other outcomes are `unverifiable`. A changed
  window suppresses the unrelated observation while retaining completion.
- `verify({ exists: false })` or `verify({ value })` samples once.
  `waitFor({ value }, { signal, timeoutMs: 3000, intervalMs: 100, stableSamples: 2, maxSamples: 30 })`
  polls without writing. Two successive successes are required by default.
  A stable mismatch at the sample limit yields `unsatisfied`. Ambiguity,
  missing evidence, a deadline without confirmation or unstable samples
  yield `unknown`. Cancellation and permission failures propagate as errors.
  Each operation shares one deadline across its reads and dispatch. Pass a
  signal tied to host revocation and stop. Retain the receipt before making
  independent checks of the application's actual result.

For direct native reads, call
`client.queryControls({ appSessionId, windowId, selector, limit, cursor })`.
Omit `cursor` for the first page. It returns the same fields as `find` plus
the owning app session and window. Each page carries at most 64 KiB of JSON
match data and one snapshot retains at most 1 MiB of matches. An oversized
record or an exhausted retention budget adds `bytes` to `incomplete`.
A smaller page alone does not mark the tree incomplete. Recheck authorization
before requesting each page. Never forward an entire page to a model by default.

### Verifying application state

A successful edit can leave the old results visible. Use an independent
application marker when one is available. In this example the application
exposes its active filter and loading state as separate controls.

```ts
import { createLocator, waitForWindow, type ComputerUseClient, type WindowTarget } from '@cherrystudio/computer-use'

async function applyFilter(client: ComputerUseClient, target: WindowTarget, value: string, signal: AbortSignal) {
  const apply = createLocator(client, target, { role: 'AXButton', name: 'Apply filter' })
  const marker = { name: 'Applied filter' }
  const receipt = await apply.act({ type: 'click' }, {
    signal, commit: { selector: marker, acceptedValue: value, rejectedValue: 'invalid' }
  })
  return receipt
}

async function checkResults(client: ComputerUseClient, target: WindowTarget, value: string, signal: AbortSignal) {
  return waitForWindow(client, target, [
    { selector: { name: 'Applied filter' }, expect: { value } },
    { selector: { name: 'Results' }, expect: { value: 'ready' } }
  ], { signal, timeoutMs: 5000 })
}
```

Keep the receipt before checking results. Without a marker, `assessment.commit`
is `unproven`. With `commit`, the SDK uses bounded AX-only window observations
before and after the single action. Select a separate, uniquely identifiable
control without filtering on its value. A change to the declared accepted or
rejected value yields `committed` or `not_committed`. An unchanged marker,
missing control, ambiguous match, partial observation or unavailable readback
leaves the commit unproven. The host decides which marker is meaningful for the
application. Never repeat a write solely because confirmation was missing.

`verifyWindow` checks 1–16 conditions once. `waitForWindow` accepts the same
conditions and the locator's polling options. Each sample evaluates every
condition on **one** bounded AX tree without a screenshot or activation.
A result based on a sample includes its `snapshotId`. A repeated snapshot
cannot confirm stability. At the sample limit, differing counterexamples
produce `unknown`. The checks never submit input or page a virtual list.

### Delivery and partial input

Locators request delivery information automatically. For direct actions use
`client.act(action, { includeDelivery: true })` or
`client.perform(action, { includeDelivery: true })`. The SDK negotiates
`actionDelivery` before the first such action. A runtime without this extension
receives one ordinary action and the optional `delivery` field stays absent.
Await an action before issuing another observation of the same window.

Windows reports `accessibility` for UI Automation, `appPost` for window messages
and `page` for CDP. Linux reports `accessibility` for AT-SPI, `global` for shared
pointer or keyboard input and `page` for CDP.
On macOS the final channel can be `accessibility`, `appPost` (targeted events),
`global`, `skyKey`, `page` (CDP), or `fixture`. A global pointer event requires
both `allowGlobalInput: true` on that action and the process setting
`OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1`. A delivery receipt
cannot establish application acceptance or unchanged foreground focus.

For extended `setValue`, a changed field that settles on a strict prefix or
suffix can throw `PARTIAL_INPUT` with `effect: 'possible'`. Stop and retain
the error. Never append or resend the missing text automatically.

After keyboard input, use a field locator to verify the expected replacement.
Supply the original text and its half-open UTF-16 selection from the authorized
pre-edit observation. The following check is read-only.

```ts
const check = await field.waitFor({
  edit: { before: 'hello world', start: 6, end: 11, text: '跨Space🙂' }
}, { signal, intervalMs: 100, maxSamples: 10 })
```

A complete replacement satisfies the check. A stable changed prefix or suffix
within unchanged surrounding text yields `unsatisfied` with `partial_input`.
Other changes yield `mismatch`. Unstable or insufficient observations yield
`unknown`. Use `verify` for a single sample. The verification result excludes
the old and new field contents. None of these checks identify who changed a field.

### Incremental AX observations

Keep one observer per authorized window and set of tree limits. Read serially.
The observer retains one complete frame. A read without `since` always returns
a full view. Use the latest unmodified view to apply a delta.

```ts
import { applyAXDelta, createAXObserver, type ComputerUseClient, type WindowTarget } from '@cherrystudio/computer-use'

async function refresh(client: ComputerUseClient, target: WindowTarget, signal: AbortSignal) {
  const observer = createAXObserver(client, target)
  const first = await observer.read({ signal })
  if (first.kind !== 'full' || first.incomplete.length) return first
  const next = await observer.read({ since: first.revision, signal })
  return next.kind === 'delta' ? applyAXDelta(first, next) : next
}
```

- `snapshotId` changes with each observation. An unchanged frame can retain
  its `revision`. Other observations, including verification, still invalidate
  native action references but leave the observer's comparison frame alone.
  Use a locator to resolve a control again before writing.
- Element IDs identify slots within a snapshot. The same ID can describe a
  different control on the next read. Deltas carry removals, indexed additions,
  complete updated records and final positions for reordered, reparented or
  resized controls. Geometry-only moves carry just the new bounds, index and ID.
  `focusedElementId` is the new focus ID or `null` when
  unknown. A revision covers only the observed elements, their order and focus.
- Full results explain the fallback in `reason`. A missing or incompatible
  revision yields `baseline_missing`. A delta at least as large as the full
  result yields `delta_too_large`. An `incomplete` result lists coverage gaps
  and clears the baseline. Never infer absence from a partial observation.
  The observer limits the serialized element array to 1 MiB and 5,000 nodes.
- The SDK computes deltas locally. It negotiates `compactAX` for stable tree slots
  and no duplicate outline. Only macOS currently reports AX focus. The runtime
  still reads a bounded AX tree. Older runtimes use `getAppState` with the
  explicit window and no screenshot. Unsupported window targeting fails.
  Drop the observer and its views when releasing the session.

### Conditional locator actions

Use `ifRevision` when a write depends on the window state you reviewed.
Pass the original observer and its latest complete revision. Use the same SDK
client, app session, window and tree limits for both the observer and locator.

```ts
import { createAXObserver, createLocator, type ComputerUseClient, type WindowTarget } from '@cherrystudio/computer-use'

async function edit(client: ComputerUseClient, target: WindowTarget, signal: AbortSignal) {
  const observer = createAXObserver(client, target)
  const view = await observer.read({ signal })
  if (view.kind !== 'full' || view.incomplete.length) return view
  const field = createLocator(client, target, { role: 'AXTextField', name: 'Search' })
  return field.act({ type: 'setValue', value: 'sample' }, {
    signal, ifRevision: { observer, revision: view.revision }
  })
}
```

The SDK privately rereads the bounded AX tree and compares all elements,
their order and the reported focus. It resolves the target and any commit
marker on that same fresh snapshot. A stale baseline, changed content or
incomplete comparison fails before input with `STALE_SNAPSHOT` and effect
`none`. Permission errors and cancellation propagate. Use
`observer.read({ since: view.revision })` to inspect changes before deciding
what to do next. The private check leaves the public delta baseline intact.

The comparison covers observed state only. Unknown focus can remain unknown,
and changes between the final read and native dispatch are still possible.
The runtime rechecks the target. A revision grants no permission and cannot
be used as a raw action's snapshot ID.

### Consecutive input

Await each `perform` and save its receipt before authorizing the next step.
Pass the remaining time and cancellation signal each time. After a selection,
macOS binds subsequent keyboard input to the selected AX control when known.
If the focused control changes or becomes unreadable, obtain a fresh observation
and review the new target. An explicit observation retires the previous keyboard
target. Stop dependent writes on error and keep all earlier receipts.
A `possible` effect can include a partial write. Never replay the sequence.

For macOS text events sent to a process, including `skyKey`, the runtime
rechecks a known focused control before each text chunk. A mismatch before
the action yields `STALE_SNAPSHOT` with effect `none`. When detected during
input the effect is `possible`. A focus check cannot recall queued events
or detect a change between the check and the post. Page-level text insertion
is a single operation.

### Observing pointer activity in a macOS app

Use `ComputerUse.start({ taskOptions: { pointerActivity: true } })` when the
host has permission to observe the controlled apps. This requires a matching
macOS runtime with Accessibility and Input Monitoring access. The SDK never
prompts for these permissions on startup. Omit the option to disable tracking.
You can combine it with [input gaps](#waiting-for-a-gap-in-desktop-input).

After the first successful observation of a window, the runtime can detect
mouse button presses and scroll events routed to that process with a usable
window ID. It ignores its own process and never subscribes to keys or mouse
movement. Another program can generate these events. Missing window IDs,
including those on some scroll events, cannot be attributed.

- Check `getWindowActivity` on the [coordinated client](#coordinating-private-clients)
  or inspect `pointerActivity` on the matching `getWindowInventory` entry. Recheck
  authorization first. A fresh observation clears the pending interval.
- Matching activity invalidates native actions, retained keyboard targets,
  query continuations and conditional AX actions even without a notice poll.
  Input already in progress can stop with a possible effect. Inspect the
  resulting state before deciding on further input.
- If tracking is interrupted, restore permission and open a new app session
  with fresh authorization. Stopping the app session or closing the task
  removes the process listener. No global listener is installed.

### Coordinating private clients

Create one coordinator per desktop in the trusted host process. Attach each
private SDK client once and use the returned client for all operations,
including locator and AX observer calls. Close each client when its task ends.
Attaching requires window enumeration and accessibility access. Windows and
Linux require the shared identity on each observed window. Native per-window
pointer notices remain specific to macOS.
Observe through the coordinated client before acting, even if the original
client already held a snapshot.

```ts
import { createDesktopCoordinator, type ComputerUseClient } from '@cherrystudio/computer-use'

const desktop = createDesktopCoordinator()

async function bind(raw: ComputerUseClient, appSessionId: string, windowId: string) {
  const client = await desktop.attach(raw)
  const target = { appSessionId, windowId }
  await client.getAppState({ ...target, activation: 'never', includeScreenshot: false })
  return {
    client,
    // Recheck the user's current grant before calling either host hook.
    activity: () => client.getWindowActivity(target),
    onAttributedExternalInput: () => desktop.reportExternalInput(client, target)
  }
}
```

- A completed action in another attached client targeting the same app
  process and window produces `otherController`. The initiating client is
  excluded. A possible effect or mixed sources produce `unknown`.
- Only a trusted host adapter with independent evidence of external input
  should call `reportExternalInput`. Exclude the host's own dispatches. This
  hook interrupts matching in-flight input. It accepts no key contents.
  The coordinator installs no OS input listener.
- Activity queries recheck window ownership through `getWindowInventory`. A notice
  contains `status: 'observed'`, `windowId`, `source` and the reporting
  interval `fromMs` to `toMs` in Unix milliseconds. No notice returns
  `status: 'unknown'`. Never infer user inactivity from that response.
- Reading a notice preserves it. A new successful observation of the window
  clears it. Old action references, cursor continuations and AX revision
  guards still expire even when the contents are identical. Re-read the
  window after activity. A changed observation in progress can also fail.
- Concurrent actions, window activation or placement, potential launches
  and permission prompts return `TARGET_UNAVAILABLE` before dispatch while
  another such request or cleanup is running. Background reads and stop
  remain available. Unconfirmed cleanup disables further disruptive work
  in the group. The coordinator never queues or retries writes.

The host still controls grants, approval ordering, task ownership and user stop
decisions. Independent processes, groups and calls through the original raw
client are outside this coordination boundary.
