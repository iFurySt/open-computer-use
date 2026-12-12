# Linux Visual Software Cursor Overlay

## User Request
Add macOS-parity visual software cursor overlay with smooth heading-driven animations to the Linux runtime (`apps/OpenComputerUseLinux`).

## Key Changes
- Ported the macOS `CursorMotionModel` heading-driven candidate Bezier paths (`direct` / `turn` / `brake` / `orbit`), 240 Hz Velocity-Verlet progress spring (`response=1.4`, `dampingFraction=0.9`), visual tip & heading springs with body lag, adaptive burst tempo (`OPEN_COMPUTER_USE_CURSOR_BURST_FLOOR`), click squash-and-bounce, and idle rotate-shake into pure Go (`cursor_motion.go`).
- Embedded `official-software-cursor-window-252.png` (`cursor_sprite.png`) and built a bilinear BGRA rasterizer with exact tip-anchor alignment and 1-bit XShape mask generation (`cursor_raster.go`).
- Implemented pure-Go (`CGO_ENABLED=0`) click-through display surfaces:
  - X11 (`cursor_surface_x11.go`): dedicated `xgb` connection, 32-bit ARGB TrueColor `OverrideRedirect` window when composited (automatic 24-bit + `XShape` bounding mask fallback when uncomposited), empty `SkInput` region for 100% click-through, and XID exclusion from window enumeration and capture occlusion checks (`x11windows.go`, `x11capture.go`).
  - Wayland (`cursor_surface_wayland.go`): direct binary wire client for `wl_compositor`, `wl_shm`, and `zwlr_layer_shell_v1` (`layer=OVERLAY`, empty `wl_region` input region) with graceful fallback to X11/XWayland or no-op.
- Added non-blocking animation controller (`cursor_overlay.go`) wired into MCP server lifecycle, `notifications/turn-ended` reset, clicks, secondary actions, drags, scrolls, and `set_value`, plus `OPEN_COMPUTER_USE_VISUAL_CURSOR` opt-out and `OPEN_COMPUTER_USE_VISUAL_CURSOR_OBSERVATION_FILE` telemetry.
- Added unit tests (`cursor_test.go`) covering spring convergence, candidate path choice, visual dynamics, sprite decoding/rasterization, controller lifecycle, generation cancellation, and MCP turn-ended reset.

## Key Affected Files
- `apps/OpenComputerUseLinux/cursor_motion.go`
- `apps/OpenComputerUseLinux/cursor_raster.go`
- `apps/OpenComputerUseLinux/cursor_sprite.png`
- `apps/OpenComputerUseLinux/cursor_surface_x11.go`
- `apps/OpenComputerUseLinux/cursor_surface_wayland.go`
- `apps/OpenComputerUseLinux/cursor_overlay.go`
- `apps/OpenComputerUseLinux/cursor_test.go`
- `apps/OpenComputerUseLinux/main.go`
- `apps/OpenComputerUseLinux/actions.go`
- `apps/OpenComputerUseLinux/clicks.go`
- `apps/OpenComputerUseLinux/writes.go`
- `apps/OpenComputerUseLinux/x11windows.go`
- `apps/OpenComputerUseLinux/x11capture.go`
