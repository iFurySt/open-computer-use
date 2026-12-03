# 2026-12-01 15:42 - Event-Driven UI Settle Detection

## User Request

Replace blind fixed sleeps after actions with structural UI settle detection that handles fast transitions, slow loading overlays, and ticking clocks/counters cleanly.

## Main Changes

- Added `UISettleDetector.swift` with `UISettleConfig`, digit/placeholder-normalized structural signatures (`steadyLabel`), loading-overlay detection (`looksLoading`), bounded polling (`waitUntilSettled`), and lightweight live AX probe (`liveProbe`).
- Wired opt-in `OPEN_COMPUTER_USE_EVENT_SETTLE=1` into `ComputerUseService.pauseBeforeReadBack(...)`.
- Added unit and timing benchmark tests in `UISettleDetectorTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/UISettleDetector.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/UISettleDetectorTests.swift`
