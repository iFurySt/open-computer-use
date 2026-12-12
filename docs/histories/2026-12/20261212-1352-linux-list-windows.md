# Linux list_windows and window_id Targeting

## User Request
Add `list_windows` and `get_app_state(window_id)` multi-window targeting parity to the Linux runtime (matching macOS #124 and Windows #206).

## Key Changes
- Added `list_windows` MCP tool (`windows_list.go`, `main.go`, `backend.go`) returning JSON `{windows: [{window_id, title, subrole, focused, minimized, modal, bounds}]}` without launching, activating, or raising the app, including foreign-PID transient dialogs (e.g., portal file choosers).
- Enabled `window_id` on `get_app_state` and CLI `snapshot --window-id <id>`, resolving strictly to the requested window (returning `STALE` if closed and `INVALID_ARGS` if owned by another app, never silently falling back to the main window).
- Preserved sticky `WindowID` across follow-up actions (`click`, `perform_secondary_action`, `scroll`, `drag`, `type_text`, `press_key`, `set_value`) and post-action read-back until `get_app_state` is called without `window_id`.
- Added unit tests (`window_targeting_test.go`) and updated `main_test.go` / `observation_cli_test.go`.

## Key Affected Files
- `apps/OpenComputerUseLinux/windows_list.go`
- `apps/OpenComputerUseLinux/window_targeting_test.go`
- `apps/OpenComputerUseLinux/axmodel.go`
- `apps/OpenComputerUseLinux/main.go`
- `apps/OpenComputerUseLinux/backend.go`
- `apps/OpenComputerUseLinux/snapshot.go`
- `apps/OpenComputerUseLinux/actions.go`
- `apps/OpenComputerUseLinux/main_test.go`
- `apps/OpenComputerUseLinux/observation_cli_test.go`
