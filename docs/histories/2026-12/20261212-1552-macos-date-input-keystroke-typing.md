# macOS Date/Stepper Input Keystroke Typing (#189)

## User Request
Enable filling `<input type="date">` controls in Chrome (and Safari) on macOS, where segmented `AXIncrementor` / `AXDateField` controls ignore `AXValue` writes and multi-character `keyboardSetUnicodeString` chunks.

## Key Changes
- Added `isDateOrStepperRole` in `ComputerUseService.swift` to bypass broken AX string writes in `typeTextUsingAccessibility` and permit keyboard fallback in `canUseKeyboardTextFallback` even when `isValueSettable` is false (e.g. Safari date segments).
- Added `InputSimulation.keystrokeSteps(for:)` and `InputSimulation.typeTextKeystrokes(_:pid:)` in `InputSimulation.swift`, sharing `postUnicodeChunk` with `typeText`, so typing into a focused `AXIncrementor` or `AXDateField` sends one discrete key event per character using real virtual keyCodes for ASCII digits/letters/whitespace.
- Threaded `perKeystroke` into `SkyKeyboardDispatcher.typeText` so background `key_method: "sky_key"` typing into segmented date/time controls uses the same per-keystroke path.
- Added unit tests in `OpenComputerUseKitTests.swift` and documented the `<input type="date">` tool sequence in `skills/open-computer-use/references/usage.md`.

## Key Affected Files
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/InputSimulation.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SkyKeyboardSimulation.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/OpenComputerUseKitTests.swift`
- `skills/open-computer-use/references/usage.md`
