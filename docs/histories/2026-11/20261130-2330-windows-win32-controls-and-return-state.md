# Win32 controls as panes, element clicks on pattern-less buttons, return_state

Reported from a real task: uploading a file through a browser's Open dialog.
Following the dialog into its own process landed separately in #211. What is
left here came up in the same task.

Problems:

- **Panes:** the managed UI Automation client loads its providers for Win32
  controls (Edit, Button, ComboBox, list views) on first use. That load fails
  when the caller is PowerShell's dynamic code, so every such control showed as
  a pane without patterns. This is also why WinForms windows exposed only panes
  on some machines.
- **Buttons without a pattern:** an element click on a Win32 button that UI
  Automation shows without a pattern (the file dialog's split Open button) fell
  through to posted mouse input, which such buttons can ignore.
- **Numeric apps:** a numeric app was read only as a pid with an unowned
  window, so a window id, or the pid of a process whose only windows are owned
  dialogs, did not resolve.
- **Large results:** every action returned the full state, about 100 KB for a
  busy browser.

Changes:

- **Providers:** the runtime registers the client-side providers through the
  public `ClientSettings.RegisterClientSideProviders` from compiled code at
  startup. Edit, Button, ComboBox and similar Win32 and WinForms controls now
  get their real control types and patterns. An earlier attempt flipped the
  loader's private flag by reflection; Windows Defender blocked the script for
  that pattern, so it is not used.
- **BM_CLICK for element clicks:** an element click on an enabled Win32 button
  without a UI Automation pattern sends `BM_CLICK` before falling back to
  posted mouse input, and says so in the result.
- **Numeric apps:** a numeric app may be a window id from `list_windows`, or a
  pid whose only windows are owned dialogs.
- **`return_state`:** action tools take `return_state=false` to leave out the
  state after acting. The state is still observed and cached, so element indexes
  stay current.
- **Screen position:** `get_app_state` says where the window is on screen, next
  to its window-relative frames and screenshot coordinates.

The Windows smokes pass with the providers registered, including #211's file
dialog smoke, and the WinForms keyboard fixture now shows its edit, document
and button controls. Go tests cover `return_state` and the screen line.

Key files: `apps/OpenComputerUseWindows/runtime.ps1`,
`apps/OpenComputerUseWindows/main.go`.
