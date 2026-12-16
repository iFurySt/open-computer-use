# @cherrystudio/computer-use

## 0.3.0

### Minor Changes

- [#42](https://github.com/CherryHQ/cherry-computer-use/pull/42) [`e6d8a28`](https://github.com/CherryHQ/cherry-computer-use/commit/e6d8a2895ca747bd69f0b052865caaa611c4d5f5) Thanks [@DeJeune](https://github.com/DeJeune)! - Extend window enumeration with coverage information and add window-bound control locators with ancestor and descendant filters. Filter results before transmission and page through one bounded observation. Recheck targets before input and verify observed values with bounded, cancellable sampling. Preserve legacy capability discovery and reject redirected observations. Reject reused window IDs when AX identity changes. Distinguish field readback from submission using a separate status control and verify multiple conditions in one window snapshot.

  Report the final macOS action channel on request, require per-action permission for global pointer events, and detect partial text writes and selection replacements without replaying input.

  Add window-scoped incremental AX observations and replay. Negotiate compact macOS snapshots with focus information, refresh action references on every read, and return a bounded full view when comparison is unsafe or more expensive.

  Allow conditional locator actions against an observer revision. Reject stale macOS keyboard targets when focus moves between controls in the same window.

  Interrupt macOS input sequences on cancellation and stop typing on a detected focus change. Release held keys and buttons before app stop completes. Preserve native cleanup failures across cancellation and timeout.

  Add an opt-in macOS SDK coordinator for private clients in one host. Reject conflicting writes and expire action references, cursors and AX revisions after a peer action or a trusted host input notice.

  Let macOS tasks wait for a bounded gap in desktop input before disruptive operations. Reject busy or unknown activity without dispatch, and keep background reads, cancellation and stop available during the wait.

  Add opt-in macOS pointer activity for observed windows. A matching external pointer event expires action references, query cursors and AX revisions and can interrupt input. The runtime only watches the target process and does not subscribe to keyboard events.

  Extend native control queries, compact observations, delivery reports and private client coordination to Windows and Linux. Add optional input gaps on Windows and X11. Wayland declines this guard when desktop-wide activity cannot be established.

- [#40](https://github.com/CherryHQ/cherry-computer-use/pull/40) [`4861bd0`](https://github.com/CherryHQ/cherry-computer-use/commit/4861bd020505185fb64fd563e8b36a21b32439d6) Thanks [@DeJeune](https://github.com/DeJeune)! - List eligible windows on macOS, Windows, and Linux with `listWindows` and observe a specific window with `getAppState({ windowId })`. Windows can fall back from a hidden or degenerate main window. Linux can disambiguate same-title windows for accessibility and requires a unique display match for screenshots and global input.

## 0.2.0

### Minor Changes

- [#37](https://github.com/CherryHQ/cherry-computer-use/pull/37) [`d45df82`](https://github.com/CherryHQ/cherry-computer-use/commit/d45df82d9e14341038a74c5ab849b7ca366d44c0) Thanks [@DeJeune](https://github.com/DeJeune)! - Add selective observations across platforms and macOS targeted queries, text selection, configurable PNG/JPEG/WebP capture, background keyboard input, opt-in virtual displays and Locked Use task protection. Keep app-scoped snapshot ownership, explicit cleanup and Cherry's existing CDP, Linux and release integrations. Improve bounded tree rendering, password redaction and Windows input target validation.

### Patch Changes

- [#37](https://github.com/CherryHQ/cherry-computer-use/pull/37) [`d45df82`](https://github.com/CherryHQ/cherry-computer-use/commit/d45df82d9e14341038a74c5ab849b7ca366d44c0) Thanks [@DeJeune](https://github.com/DeJeune)! - Wait for asynchronous macOS text-selection readback without repeating input. Correct Windows per-monitor DPI coordinates, wheel direction and screen coordinates, classic child-control click routing, and virtual-desktop pointer normalization while preserving Cherry's existing hosted-app input paths.

  Fix Windows SDK bridge startup by correcting the omitted-accessibility-tree response syntax.

- [#37](https://github.com/CherryHQ/cherry-computer-use/pull/37) [`d45df82`](https://github.com/CherryHQ/cherry-computer-use/commit/d45df82d9e14341038a74c5ab849b7ca366d44c0) Thanks [@DeJeune](https://github.com/DeJeune)! - Restore macOS background windows through a private recovery process after abrupt task exit, roll back failed observations, and cancel requests during task-protection setup. Preserve virtual display arrangements, resolve inactive save panels, and stop Locked Use preparation when hardware monitoring becomes unavailable.

- [#37](https://github.com/CherryHQ/cherry-computer-use/pull/37) [`d45df82`](https://github.com/CherryHQ/cherry-computer-use/commit/d45df82d9e14341038a74c5ab849b7ca366d44c0) Thanks [@DeJeune](https://github.com/DeJeune)! - Backport upstream desktop reliability fixes: constrain macOS click candidates to the intended target, validate snapshot geometry, verify macOS and Windows setValue results, and preserve literal Windows/Linux set_value payloads. Keep Cherry's SDK sessions, CDP input and release identity.

## 0.1.11

### Patch Changes

- [#35](https://github.com/CherryHQ/cherry-computer-use/pull/35) [`f2edfdd`](https://github.com/CherryHQ/cherry-computer-use/commit/f2edfddccbe103e04cbb67a4e5ccb60630b331bd) Thanks [@DeJeune](https://github.com/DeJeune)! - Add a read-only getAppIcon API for host UI presentation, independent of tool results and app control sessions. macOS, Windows and Linux return bounded PNGs. Windows resolves executable and AppsFolder icons; Linux reads desktop-entry icons through GTK 3 and GdkPixbuf (including SVG and theme icons), with unavailable fallback when the libraries or icon are missing.

## 0.1.10

### Patch Changes

- [#33](https://github.com/CherryHQ/cherry-computer-use/pull/33) [`b8155b8`](https://github.com/CherryHQ/cherry-computer-use/commit/b8155b8ade948266bef767238b10cc38dcfd68fc) Thanks [@DeJeune](https://github.com/DeJeune)! - Report a malformed response as a failed request instead of unconfirmed cleanup.

  `RuntimeConnection.request` used to fail the whole connection when a result did not match the protocol.
  Failing disposes both pipes, so the graceful shutdown could never be sent and `close()` always ended in
  `CLEANUP_FAILED` with `cleanup: 'unconfirmed'`, which hosts surface as a permanent "cleanup unconfirmed"
  state that blocks every later call. Response-shape defects now reject only that request, the session stays
  usable, and shutdown can complete. Ownership checks moved to a separate `owned` predicate because a response
  that claims another session's data is a trust breach, not a shape defect, and must still fail the connection.
  Windows pre-dispatch refusals (UIA text fallback disabled, unsupported click methods, hosted scroll without
  ScrollPattern) now report `effect: 'none'` with `UNSUPPORTED_CAPABILITY` instead of claiming a possible effect.

## 0.1.9

### Patch Changes

- [#27](https://github.com/CherryHQ/cherry-computer-use/pull/27) [`fd2abb8`](https://github.com/CherryHQ/cherry-computer-use/commit/fd2abb899f7f1b6f8324af4619ff9ac4e644c7fa) Thanks [@DeJeune](https://github.com/DeJeune)! - On macOS, advertise setValue only for writable text controls, report preflight input rejections without marking the session as having uncertain effects, and avoid applying screenshot scaling twice during accessibility hit testing.

## 0.1.8

### Patch Changes

- [#26](https://github.com/CherryHQ/cherry-computer-use/pull/26) [`528567b`](https://github.com/CherryHQ/cherry-computer-use/commit/528567bc50e77bdfc5fcf5d2ac57babd4a3b6cf6) Thanks [@DeJeune](https://github.com/DeJeune)! - Support identity-authorized installed application launch on Windows and Linux.
  Windows resolves AppsFolder applications and canonical executables; Linux resolves
  XDG desktop entries and launches them through D-Bus activation or Exec, without GIO tools. Preserve running-only rebinding,
  revalidate identity before effects, and wait for the matching accessible window.

## 0.1.7

### Patch Changes

- [#24](https://github.com/CherryHQ/cherry-computer-use/pull/24) [`144f513`](https://github.com/CherryHQ/cherry-computer-use/commit/144f5138bac1188813191e2aa2bb5e75365ca4c6) Thanks [@DeJeune](https://github.com/DeJeune)! - Derive `listApps()` app IDs from the running process, so an ID stays valid across runtime restarts until the app exits.

## 0.1.6

### Patch Changes

- [#22](https://github.com/CherryHQ/cherry-computer-use/pull/22) [`eccd8bd`](https://github.com/CherryHQ/cherry-computer-use/commit/eccd8bd4579339a6e5f37b53d19998a3231af0ef) Thanks [@DeJeune](https://github.com/DeJeune)! - Resolve installed macOS application identities without launching so hosts can enforce stopped-app policy before effects. Return stable identities on running apps and validate the authorized identity before launch.

## 0.1.5

### Patch Changes

- [#20](https://github.com/CherryHQ/cherry-computer-use/pull/20) [`4b491ca`](https://github.com/CherryHQ/cherry-computer-use/commit/4b491ca57b494cea33e9d2aceda5b616a2079a4a) Thanks [@DeJeune](https://github.com/DeJeune)! - Add `perform` for actions without implicit capture, preserving snapshot-scoped element input and revalidated keyboard targets. Add `resolveApp` with unambiguous running-app lookup and background application launch on macOS. Existing `act` behavior remains compatible. Install matching SDK/native packages to use the new methods.

  Add `includeScreenshot: false` for AX-only observations without native capture on all three platforms.

## 0.1.4

### Patch Changes

- [#17](https://github.com/CherryHQ/cherry-computer-use/pull/17) [`3f56efb`](https://github.com/CherryHQ/cherry-computer-use/commit/3f56efb1a2ca6be266dd3b5f821a1bfd7ba3f808) Thanks [@DeJeune](https://github.com/DeJeune)! - On Linux Wayland desktops, clicks on elements of X11 apps running under XWayland now land where the element is: GNOME draws shadows inside such windows, which shifted the computed points. Under GNOME, the CLI no longer sends XTEST input to XWayland windows, which XWayland there drops until a portal dialog allows it; those windows now go through the Shell extension or the RemoteDesktop portal like other windows, and with the extension, text outside ASCII is refused for them before anything is sent.

## 0.1.3

### Patch Changes

- [#12](https://github.com/CherryHQ/cherry-computer-use/pull/12) [`c749f60`](https://github.com/CherryHQ/cherry-computer-use/commit/c749f60239b20823dabc34795dde9fde3f9e6d1a) Thanks [@DeJeune](https://github.com/DeJeune)! - On GNOME Wayland, the Linux runtime can now capture windows and send pointer and keyboard input through the Cherry Computer Use GNOME Shell extension (GNOME 46–50). Install it with `open-computer-use install-gnome-extension` and log in again; `requestPermissions({ ids: ['gnomeShell'] })` then shows the Shell's dialog, and a top bar indicator stops desktop control at any time. The extension captures covered windows, clicks only when the target owns the point, sends keys only to the focus window, and types any Unicode into text-input clients. `getPermissionStatus` reports `gnomeShell` on GNOME. Without the extension, GNOME keeps the RemoteDesktop portal keyboard.

- [#14](https://github.com/CherryHQ/cherry-computer-use/pull/14) [`2cee038`](https://github.com/CherryHQ/cherry-computer-use/commit/2cee0387d445f4b9055978d69a05dffc3ea5f7de) Thanks [@DeJeune](https://github.com/DeJeune)! - On KDE Plasma 6 (Wayland), the Linux runtime can now capture windows and send pointer and keyboard input through KWin. Run `open-computer-use install-kde-integration` once (no new login): it authorizes the runtime's helper for KWin's window capture and input. Clicks are pressed only once the cursor is at the point and the target is the topmost window there, so panels, notifications and other windows are detected; keys go only to the active target, and text the keyboard layout lacks is refused unless it goes into a focused text field. `getPermissionStatus` reports `kdeIntegration`.

## 0.1.2

### Patch Changes

- [#10](https://github.com/CherryHQ/cherry-computer-use/pull/10) [`3be2d65`](https://github.com/CherryHQ/cherry-computer-use/commit/3be2d6568817f5b3b154b1fab45ed6340be28e52) Thanks [@DeJeune](https://github.com/DeJeune)! - Share one native AT-SPI/X11 engine between the Linux SDK runtime and CLI/MCP, and drop the Linux runtime's Python dependency. The Linux SDK supports secondary actions, `setValue` with range checks and read-back, and `typeText` into the one focused editable field. On X11, pointer clicks, drag, key presses, page scrolling and typing without a focused field require `allowGlobalInput: true`, check that the target window has focus or lies under the pointer, and are released by a guard process if the runtime exits abnormally. On Wayland, key presses, page scrolling and typing without a focused field use a virtual keyboard on Sway and Hyprland (no dialog, any character, bound to the compositor's focused window) and the RemoteDesktop portal elsewhere after `requestPermissions({ ids: ['remoteDesktop'] })`. On Sway and Hyprland, window screenshots come from the compositor (Sway screen copy of the window's region, Hyprland toplevel export) at the window's logical size, and pointer clicks and drag use a virtual pointer that must leave the target focused under the pointer (focus follows the mouse) before any button is pressed; other Wayland compositors report capture and pointer input as unsupported. The Linux runtime packages now ship the Wayland helper (`open-computer-use-wayland`) next to the runtime, linked against glibc 2.28 so it starts on Debian 10, RHEL 8 and later.

- [#8](https://github.com/CherryHQ/cherry-computer-use/pull/8) [`67ee9e9`](https://github.com/CherryHQ/cherry-computer-use/commit/67ee9e94631be0fcb8eae7e09e59a217a3e8c36f) Thanks [@DeJeune](https://github.com/DeJeune)! - Use the existing Windows engine for all SDK actions and structured observation. Fix UTF-8 command decoding on Chinese Windows and return malformed-payload errors without disabling the session. Preserve snapshot validation, cancellation and directed input cleanup.

## 0.1.1

### Patch Changes

- [#5](https://github.com/CherryHQ/cherry-computer-use/pull/5) [`b6a68c2`](https://github.com/CherryHQ/cherry-computer-use/commit/b6a68c2bbe0946ca0b0b792288cc74f9de34cb0d) Thanks [@DeJeune](https://github.com/DeJeune)! - Install the matching native runtime automatically on macOS, Windows and Linux (arm64/x64). macOS release helpers are Developer ID signed and notarized. Validate installed SDK and runtime tarballs before publishing; keep the CLI private.

## 0.1.0

### Patch Changes

- [#2](https://github.com/CherryHQ/cherry-computer-use/pull/2) [`f854441`](https://github.com/CherryHQ/cherry-computer-use/commit/f854441522345489fb0b5857883228c93016917c) Thanks [@DeJeune](https://github.com/DeJeune)! - Adopt Cherry Computer Use branding and the dedicated macOS helper identity. Publish the TypeScript SDK under the Cherry Studio scope; native CLI distribution remains local only.
