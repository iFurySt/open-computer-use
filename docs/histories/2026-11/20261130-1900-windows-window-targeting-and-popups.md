# Windows window targeting and popups

Two gaps against Codex and Claude computer use on Windows.

**One window per app.** `get_app_state` observed one window per app: its
topmost unowned window, or a modal dialog blocking it. A second top-level
window, an owned tool window (a Find dialog) or a specific browser window could
only be reached by title, and an action could land on a different window than
the one observed when the z-order changed.

**Menus and popups.** Open context menus, dropdown lists and other popups are
separate top-level windows. The app's UI Automation tree did not include them
(WPF lists owned popups under their owner; Win32, WinForms and others do not),
and the window screenshot never showed them, so an agent could not see or pick
a menu item.

Changes:

- `list_windows` lists visible windows with a `window_id` (the HWND), app, pid,
  kind (`window`, `owned`, `popup` or `taskbar`), title, class, owner and
  position. An optional `app` limits it to one app.
- `get_app_state` takes `window_id` and observes that window. The app must
  resolve to the same process. Actions act on the window observed last for the
  app: the bridge sends its handle as `window_id`, so a window raised in the
  meantime no longer receives the input. If an action closes the observed
  window, the follow-up observation falls back to the app's default window.
- Popups of the observed app are found among its visible top-level windows:
  `#32768` menus, `ComboLBox` lists, and `WS_POPUP` windows that are owned,
  topmost, tool or no-activate windows. Tooltips, shadows, IME windows, the
  desktop and the taskbars are excluded. A popup needs only to be visible and
  20 px each way, since menus are below the screenshot area minimum.
- `get_app_state` adds a `Popup window <id>` section per popup with its
  elements, numbered after the main tree, from a reserved share of the node
  budget. A popup UI Automation already lists under its owner is not repeated;
  its elements are tagged with the popup's HWND instead. The screenshot draws
  each popup where it overlaps the window, captured from its own HWND.
- Element actions on popup elements resolve them in the popup, and posted
  fallbacks go to the popup HWND with its own bounds and size checks.

Checked with `windows-popup-smoke.ps1` on a WPF fixture: an open context menu
is listed and its item runs by element index; `list_windows` and `window_id`
reach a second window whose button the next click presses; a window of another
app is refused. `windows-app-resolution.test.ps1` covers `window_id`
resolution, popup classification and `list_windows`; Go tests cover the
argument, the observed-window pinning and the tool. On this machine WinForms
windows expose only bare panes to the runtime, so a WinForms menu is detected
and drawn but its items are not listed.

Key files: `apps/OpenComputerUseWindows/runtime.ps1`,
`apps/OpenComputerUseWindows/main.go`,
`scripts/tests/windows-popup-smoke.ps1`,
`scripts/tests/fixtures/WindowsPopupFixture.ps1`,
`scripts/tests/windows-app-resolution.test.ps1`.

### Maintainer review on 2026-12-01

Integrated the Windows window and popup change after #204. The squash diff
excludes #205's prewarmed runtime. The `list_windows` response shares the
macOS JSON shape for ID, title, and bounds. Exact selection checks the app's
resolved PID and binds read-back to the observed HWND. Popup composition
and input require a proven owner chain to the target. A bound snapshot
omits focus and selection from other windows of the same process.

Windows GitHub Actions passed the real WPF popup and second-window regression
through native MCP. The shared JS adapter consumes the same `windows` array
on both platforms. See the [window targeting plan](../../exec-plans/completed/20261201-window-targeting.md).
