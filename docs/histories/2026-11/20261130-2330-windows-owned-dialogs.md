# Windows dialogs from other processes, and Win32 controls as panes

Reported from a real task: uploading a file through a browser's Open dialog.

The agent observed the browser and clicked "Upload an image…", and the Open
dialog appeared. Then:

- `set_value` and `type_text` failed with "Target window is disabled and no
  active modal window was found".
- `get_app_state` with the dialog's window id or its process id as the app
  failed with `appNotFound`.
- The dialog's File name box and its Open and Cancel buttons were bare panes,
  with no pattern to set or press.

Causes:

- **Modal lookup:** when an app's window is disabled, the runtime looks for the
  dialog it owns, but only in the app's own process. Chromium browsers show the
  file dialog from another process, owned by the browser window.
- **Numeric apps:** a numeric app is read as a pid, and only processes with an
  unowned window match. The dialog's process has only an owned window, and a
  window id was never accepted.
- **Panes:** the managed UI Automation client loads its providers for Win32
  controls (Edit, Button, ComboBox, list views) on first use. That load fails
  when the caller is PowerShell's dynamic code, so every such control showed as
  a pane without patterns. This is also why WinForms windows exposed only panes
  on some machines.

Changes:

- **Providers:** the runtime registers the client-side providers through the
  public `ClientSettings.RegisterClientSideProviders` from compiled code at
  startup. Edit, Button, ComboBox and similar Win32 and WinForms controls now
  get their real control types and patterns. An earlier attempt flipped the
  loader's private flag by reflection; Windows Defender blocked the script for
  that pattern, so it is not used.
- **Dialogs from other processes:** when the app's window is disabled, the
  runtime follows the dialog it owns into another process. It prefers the
  app's own dialogs. Observation and input then go to the dialog and its
  process.
- **window_id:** `window_id` accepts a window owned by one of the app's windows,
  and `list_windows` for the app lists it.
  A numeric app may be a window id from `list_windows`, or a pid whose only
  windows are owned dialogs.
- **BM_CLICK fallback:** a click on a Win32 button that UI Automation shows
  without a pattern sends `BM_CLICK` before falling back to posted mouse input.
  The file dialog's split Open button is one such button.
- **`return_state`:** action tools take `return_state=false` to leave out the
  state after acting. The state is still observed and cached, so element indexes
  stay current. This keeps a busy browser's 100 KB tree out of each result.
- **Screen position:** `get_app_state` says where the window is on screen, next
  to its window-relative frames and screenshot coordinates.

Checked with `windows-dialog-smoke.ps1`. A WinForms owner window gets an Open
dialog shown by a second process:

- Observing the app reaches the dialog.
- The dialog's window id works as the app.
- The File name box takes a path, and Open (pressed with `BM_CLICK`) returns
  that file.

The other Windows smokes pass with the providers registered, and the WinForms
keyboard fixture now shows its edit, document and button controls. Go tests
cover `return_state` and the screen line.

Key files: `apps/OpenComputerUseWindows/runtime.ps1`,
`apps/OpenComputerUseWindows/main.go`,
`scripts/tests/windows-dialog-smoke.ps1`,
`scripts/tests/fixtures/WindowsDialogFixture.ps1`.
