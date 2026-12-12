# macOS Attached Sheets and Blocking XPC Open/Save Panel Detection (#82)

## User Request
Resolve #82 where Firefox's native Open/Save file picker is visible in the screenshot while `get_app_state` and background input target the blocked webpage behind it, and targeting `com.apple.appkit.xpc.openAndSavePanelService` fails with `cgWindowNotFound`.

## Key Changes
- Added `attachedSheet(of:)` in `AccessibilitySnapshot.swift` so `preferredFocusedWindow` and `windowElement(for:appElement:)` promote a resolved window to an attached `AXSheet` (including nested sheets) even when the host app keeps `AXFocusedWindow` on the underlying browser window.
- Added `ModalOverlayDetection.swift` (`findBlockingModalWindow`, `isOpenSavePanelServiceOwner`, `isBlockingModalStillActive`, snapshot/refusal messages) to detect overlapping `com.apple.appkit.xpc.openAndSavePanelService` panels and same-app higher-layer modal sheets stacked above the observed window without flagging normal layer-0 sibling windows.
- Updated `SnapshotBuilder.build` to promote the snapshot root, capture, and `inputPID` to an accessible `openAndSavePanelService` panel when present, or attach `blockingModal` + `modalOverlayNote` when the blocking modal is unexposed in AX; also allowed `WindowCapture.resolve` to match exact `SkyLight` window IDs when targeting `openAndSavePanelService` directly.
- Updated `ComputerUseService` to route input to `snapshot.inputPID` and fail closed (`requireNoUnexposedBlockingModal`) instead of leaking element or background input into a webpage blocked by an unexposed modal picker.
- Added unit tests in `ModalOverlayDetectionTests.swift`.

## Key Affected Files
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ModalOverlayDetection.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AccessibilitySnapshot.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/ModalOverlayDetectionTests.swift`
