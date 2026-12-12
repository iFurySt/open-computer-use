# Linux Empty Chromium/Electron Web Tree Hint (#51)

## User Request
Resolve the remaining Linux accessibility gap tracked in #51: when Chromium or Electron apps register on AT-SPI2 without `--force-renderer-accessibility`, their `document web` container has zero children and leaves callers without actionable guidance.

## Key Changes
- Added `hasOnlyEmptyWebDocuments` and `emptyWebAreaHintLine` in `apps/OpenComputerUseLinux/snapshot.go` so `buildSnapshot` appends a clear `--force-renderer-accessibility` note when every rendered `document web` container is empty (and not truncated, read-cut, or depth-clipped).
- Added unit and fake-bus regression tests in `apps/OpenComputerUseLinux/snapshot_web_hint_test.go`.
- Added the Linux `--force-renderer-accessibility` note to `README.md` and `README.zh-CN.md`.

## Key Affected Files
- `apps/OpenComputerUseLinux/snapshot.go`
- `apps/OpenComputerUseLinux/snapshot_web_hint_test.go`
- `README.md`
- `README.zh-CN.md`
