# Linux X11 Clipboard Paste Fallback and Combo-Box set_value

## User Request
Close the two explicit Linux gaps in `docs/QUALITY_SCORE.md`: clipboard paste fallback for characters outside the active keyboard layout (and long text) plus combo-box option selection in `set_value`.

## Key Changes
- Added pure-Go ICCCM 2 X11 `CLIPBOARD` selection owner/reader (`clipboard_x11.go`) with server timestamps, INCR chunked transfers, and in-place clipboard restore that never clobbers a copy made by another client in the meantime.
- Added Wayland `wl-copy`/`wl-paste` helpers (`clipboard.go`) and `typeOrPaste` (`paste.go`) wired into `fieldcheck.go` and `writes.go`, falling back to `CLIPBOARD` + `Ctrl+V` when text is long or contains runes missing from `x11Backend.typesOnLayout` (`x11input.go`).
- Added combo-box option selection (`combo.go`, `atspi_write.go`) wired into `setElementValue` (`writes.go`) for non-editable `combo box` controls, supporting AT-SPI `Selection` (with GTK4 virtualized-index guard and popover commit), item actions, and pointer-click fallback with read-back verification.
- Added unit tests (`clipboard_test.go`).

## Key Affected Files
- `apps/OpenComputerUseLinux/clipboard.go`
- `apps/OpenComputerUseLinux/clipboard_x11.go`
- `apps/OpenComputerUseLinux/clipboard_test.go`
- `apps/OpenComputerUseLinux/paste.go`
- `apps/OpenComputerUseLinux/combo.go`
- `apps/OpenComputerUseLinux/atspi_write.go`
- `apps/OpenComputerUseLinux/x11input.go`
- `apps/OpenComputerUseLinux/fieldcheck.go`
- `apps/OpenComputerUseLinux/writes.go`
