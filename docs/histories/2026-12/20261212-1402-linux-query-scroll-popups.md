# Linux query Tool, Scroll Parity, Popup Screenshot Compositing, and Hygiene

## User Request
Complete remaining Linux MCP parity with macOS/Windows: targeted `query` tool, coordinate/window-center `scroll` without `element_index`, popup/menu screenshot compositing on X11, and removing the accidentally committed Linux binary.

## Key Changes
- Added `query` tool (`query.go`, `main.go`, `backend.go`) matching macOS's schema and JSON output (`matches`, `truncated`, `stop_reason`, `visited_nodes`, `window_id`, `max_nodes`, `limit`) while reusing `readWindow`, `walkAX`, and `translateRole` with zero duplicate tree-walking code. Registers returned indexes in a lite snapshot so follow-up element actions work immediately.
- Updated `scroll` (`main.go`, `actions.go`) to match macOS PR #212: `element_index` is now optional, paired `(x, y)` coordinates are accepted, and omitting both scrolls at the window center.
- Added same-PID override-redirect popup/menu compositing in `x11capture.go` (`compositePopups`) so open menus and dropdown lists appear in window screenshots.
- Removed the accidentally committed `apps/OpenComputerUseLinux/opencomputeruselinux` binary, added it to `.gitignore`, and updated `docs/QUALITY_SCORE.md`.
- Added unit tests (`query_scroll_test.go`) and updated `main_test.go`.

## Key Affected Files
- `apps/OpenComputerUseLinux/query.go`
- `apps/OpenComputerUseLinux/query_scroll_test.go`
- `apps/OpenComputerUseLinux/main.go`
- `apps/OpenComputerUseLinux/backend.go`
- `apps/OpenComputerUseLinux/actions.go`
- `apps/OpenComputerUseLinux/x11capture.go`
- `apps/OpenComputerUseLinux/main_test.go`
- `.gitignore`
- `docs/QUALITY_SCORE.md`
