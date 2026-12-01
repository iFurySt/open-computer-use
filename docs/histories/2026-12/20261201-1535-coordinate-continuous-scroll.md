# 2026-12-01 15:35 - Coordinate & Continuous Pixel Scroll (#190)

## User Request

Support scrolling without `element_index` (at screenshot `(x, y)` coordinates or window center) and add trackpad-like continuous pixel scrolling (`scroll_mode: "continuous"`).

## Main Changes

- Made `element_index` optional in `scroll` tool schema (`ToolDefinitions.swift`) and added optional `x`, `y`, and `scroll_mode` (`line` | `continuous`).
- Updated `ComputerUseToolDispatcher.swift` and `ComputerUseService.scroll(...)` to support element-based, coordinate-based, and window-center scrolling with pair validation for `x`/`y`.
- Added `ScrollMode` and `InputSimulation.makeScrollEvent(...)` emitting `CGEvent` with `.pixel` units and `scrollWheelEventIsContinuous = 1` when `scroll_mode == "continuous"`.
- Added unit tests in `ScrollCoordinateAndContinuousTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ToolDefinitions.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseToolDispatcher.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/InputSimulation.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/ScrollCoordinateAndContinuousTests.swift`
