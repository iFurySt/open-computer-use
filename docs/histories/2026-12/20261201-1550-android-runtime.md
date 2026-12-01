# 2026-12-01 15:50 - Experimental Android Runtime (`OpenComputerUseAndroid`)

## User Request

Add an Android runtime (`apps/OpenComputerUseAndroid`) alongside `OpenComputerUseLinux` and `OpenComputerUseWindows`, using a persistent APK-less `app_process` UiAutomation daemon for sub-40 ms screen reads and a zero-dependency Node.js MCP server.

## Main Changes

- Added `apps/OpenComputerUseAndroid/agent/src/ocu/Agent.java` + `build.sh`: persistent `app_process` UiAutomation daemon reading live accessibility trees without waiting for idle, injecting input in-process, performing accessibility `setText`, and scaling JPEG screenshots on-device.
- Added `apps/OpenComputerUseAndroid/bridge.mjs`: framed binary IPC channel, persistent `adb shell`, XML tree parser, and clock/placeholder-normalized `settleSignature`.
- Added `apps/OpenComputerUseAndroid/mcp.mjs`: zero-dependency JSON-RPC 2.0 stdio MCP server exposing the 9-tool OCU contract.
- Added end-to-end tests in `apps/OpenComputerUseAndroid/android_runtime.test.mjs` and documentation in `apps/OpenComputerUseAndroid/README.md`.

## Affected Files

- `apps/OpenComputerUseAndroid/agent/src/ocu/Agent.java`
- `apps/OpenComputerUseAndroid/agent/build.sh`
- `apps/OpenComputerUseAndroid/bridge.mjs`
- `apps/OpenComputerUseAndroid/mcp.mjs`
- `apps/OpenComputerUseAndroid/android_runtime.test.mjs`
- `apps/OpenComputerUseAndroid/README.md`
