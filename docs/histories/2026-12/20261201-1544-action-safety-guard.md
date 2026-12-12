# 2026-12-01 15:44 - Overlapping-Element & Risky-Action Safety Guard (#15, #39)

## User Request

Add an opt-in code-level safety guard that blocks unconfirmed clicks on destructive/financial actions (including overlapping elements hidden beneath stale AX overlays via `riskyUnder`) and blocks writing to password fields (`AXSecureTextField`).

## Main Changes

- Added `ActionSafetyGuard.swift` with `isRiskyLabel`, `riskyUnder` coordinate hit-testing across all snapshot elements, `evaluateClick`, and `evaluateTextWrite` (`AXSecureTextField` guard), gated behind `OPEN_COMPUTER_USE_SAFETY_GUARD=1`.
- Wired click and `set_value` safety checks into `ComputerUseService.swift`.
- Added unit tests in `ActionSafetyGuardTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ActionSafetyGuard.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/ActionSafetyGuardTests.swift`
