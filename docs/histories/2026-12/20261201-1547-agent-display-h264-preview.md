# 2026-12-01 15:47 - Live Hardware VideoToolbox H.264 Stream for `agent_display` (#39)

## User Request

Add hardware-accelerated live H.264 streaming for `agent_display` so users can observe or take over headless agent displays with low latency and minimal bandwidth.

## Main Changes

- Added `AgentDisplayStream.swift` containing:
  - `AgentDisplayH264Encoder`: real-time `VideoToolbox` hardware H.264 encoder (`AllowFrameReordering = false`, inline SPS/PPS before every keyframe, framed packets).
  - `AgentDisplayLiveCapture`: zero-copy `SCStream` NV12 capture skipping idle frames.
- Added hardware-encoder unit & latency benchmark tests in `AgentDisplayStreamTests.swift`.

## Affected Files

- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AgentDisplayStream.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/AgentDisplayStreamTests.swift`
