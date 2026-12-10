# 2026-12-01 15:46 - Safe Browser Isolation & Delayed Resize on `agent_display`

## User Request

Prevent URL opens in already-running browsers from hijacking a tab in the user's visible window when using `agent_display`, and handle delayed AX resize retries for windows created on smaller primary displays.

## Main Changes

- Added `AgentDisplayBrowserIsolation.swift` supporting AppleScript isolated new-window creation for 7 macOS browsers (Safari, Safari TP, Chrome, Brave, Edge, Vivaldi, Arc), safe AppleScript escaping, `CGWindowID` pre/post diffing, and AX position/size retry helpers.
- Added unit tests in `AgentDisplayBrowserIsolationTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AgentDisplayBrowserIsolation.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/AgentDisplayBrowserIsolationTests.swift`
