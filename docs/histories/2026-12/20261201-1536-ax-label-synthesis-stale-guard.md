# 2026-12-01 15:36 - Descendant-Text Label Synthesis & Stale-Label Guard

## User Request

Synthesize readable labels from descendant text for unnamed pressable AX controls and verify the live element's label hasn't shifted before firing `AXPress`.

## Main Changes

- Added `AXLabelAndStaleGuard.swift` providing depth-3 descendant text synthesis for unnamed pressable roles (`AXButton`, `AXCheckBox`, `AXLink`, etc.), stale-label verification prior to `AXPress`, and window-chrome button helpers.
- Wired label synthesis into `AccessibilitySnapshot.swift` when a pressable element has no own title or label.
- Wired live label verification before `AXPress` in `ComputerUseService.swift` (opt-out via `OPEN_COMPUTER_USE_DISABLE_STALE_LABEL_GUARD=1`).
- Added unit tests in `AXLabelAndStaleGuardTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AXLabelAndStaleGuard.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AccessibilitySnapshot.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/AXLabelAndStaleGuardTests.swift`
