# Windows taskbar is an app

Agents could not observe or act on the Windows taskbar. `get_app_state` for
`explorer` returned a single 1x1 pane with no screenshot, and `list_apps` did
not list explorer at all, so taskbar screenshots needed a separate screen grab.

Three causes:

- App resolution took a process's topmost visible unowned window. explorer
  owns several, and the topmost is a 1x1 helper window, not `Shell_TrayWnd`.
- `list_apps` showed each app's topmost window and skipped the app when that
  window could not be captured, which hid explorer.
- A screenshot needed at least 64 px on each side, in both `runtime.ps1` and
  `main.go`. A taskbar is 48 px tall at 100% scaling.

Changes:

- A name or title match picks the app's topmost capturable ordinary window,
  then its primary taskbar, then another taskbar, then the topmost window, so
  element actions still resolve. The always-on-top taskbar no longer shadows a
  File Explorer window.
- Each taskbar is an app: `Taskbar` (`Shell_TrayWnd`) and `Taskbar 2`,
  `Taskbar 3`, ... for on-screen `Shell_SecondaryTrayWnd` windows, left to
  right. `list_apps` lists them with their position and size, and the server
  instructions name them.
- The minimum screenshot side is 24 px. The 20,000 px² minimum area is kept,
  so small degenerate windows are still dropped.

`windows-app-resolution.test.ps1` covers taskbar naming and numbering, an
unknown taskbar number, explorer preferring File Explorer over its 1x1 helper
and the taskbars, the fallback to the primary taskbar, and the `list_apps`
lines. Checked on a three-monitor Windows 11 desktop: all three taskbars return
their buttons and a screenshot, and an element action on the primary taskbar
resolves it again.

Key files: `apps/OpenComputerUseWindows/runtime.ps1`,
`apps/OpenComputerUseWindows/main.go`,
`scripts/tests/windows-app-resolution.test.ps1`.
