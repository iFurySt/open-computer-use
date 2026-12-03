# 2026-12-01 15:39 - In-Process Apple Vision OCR Fallback

## User Request

Add an in-process Apple Vision OCR fallback (`VNRecognizeTextRequest`) when a window's Accessibility tree is sparse or empty, augmenting the snapshot with clickable OCR elements.

## Main Changes

- Added `VisionOCRFallback.swift` using Apple's `Vision` framework in-process on the `CGImage` already captured by ScreenCaptureKit (zero external dependencies).
- Implemented reading-order row/column grouping, icon-glyph cleanup, confidence filtering, and deduplication against existing AX labels.
- Wired automatic sparse-tree augmentation (default threshold ≤ 15 non-menu elements, configurable via `OPEN_COMPUTER_USE_OCR_FALLBACK` and `OPEN_COMPUTER_USE_OCR_SPARSE_THRESHOLD`) into `AccessibilitySnapshot.swift`.
- Added unit + real Vision OCR benchmark tests in `VisionOCRFallbackTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/VisionOCRFallback.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AccessibilitySnapshot.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/VisionOCRFallbackTests.swift`
