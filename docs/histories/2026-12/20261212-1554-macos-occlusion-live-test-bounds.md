# macOS OcclusionKeepAliveLiveTests Display-Height Independence (#225)

## User Request
Fix `OcclusionKeepAliveLiveTests` failing on displays taller than ~1030 pt (such as 16" MacBook Pro 1728x1117 pt), where `OpenComputerUseFixture`'s hardcoded AppKit bottom-up `contentRect` left Chrome's top edge uncovered, and document the idle-desktop assumption.

## Key Changes
- Added `OcclusionKeepAliveLiveTests.coveringFrame(for:padding:)`, `positionWindowViaAccessibility(pid:frame:)`, and `waitForCoveringBounds(...)` so the covering fixture window is aligned directly over Chrome's Quartz bounds via Accessibility on any display height.
- Added `testCoveringFrameContainsTargetAcrossDisplayHeights()` unit test covering tall and edge-adjacent target bounds.
- Documented the idle-desktop requirement in `OcclusionKeepAliveLiveTests`.

## Key Affected Files
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/OcclusionKeepAliveLiveTests.swift`
