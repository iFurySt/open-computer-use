# OpenComputerUseAndroid

Experimental Android runtime for `open-computer-use` exposing the standard 9-tool MCP surface (`list_apps`, `get_app_state`, `query`, `click`, `scroll`, `drag`, `type_text`, `set_value`, `press_key`) over `adb`.

## Architecture

Instead of spawning a fresh `adb` + `uiautomator dump` JVM on every step (which takes ~2 s per read and hangs for ~10 s on live-updating screens like clocks or stopwatches), `OpenComputerUseAndroid` keeps two persistent channels open:

1. **`ocu.Agent`** (`agent/src/ocu/Agent.java`, ~10 KB `.dex.jar`, no APK install): an `app_process` UiAutomation client pushed to `/data/local/tmp/ocu-agent.jar` on MD5 mismatch. Reads the live accessibility cache in **2–40 ms**, injects input in-process, sets Unicode text via accessibility actions (~20 ms, no soft keyboard), and captures on-device scaled JPEG screenshots.
2. **Persistent `adb shell`**: handles package listing (`pm list packages`), app launches (`monkey`), and optional boot tuning (`ANDROID_BOOT_SETTINGS`).

## Measured Performance (Android 15 Emulator)

| Operation | `adb` + `uiautomator dump` | `ocu.Agent` Persistent Channel |
|---|---|---|
| Accessibility tree read | ~2,000 ms (fails after ~10 s on ticking screens) | **2–40 ms** (works on ticking screens) |
| Unicode text entry | 800–1,100 ms (tap + soft keyboard) | **20 ms** (accessibility `setText`) |
| Screenshot capture | ~440 ms PNG + host resize | On-device scaled JPEG |

## Usage

```bash
# Build the ~10 KB dex agent once (requires Android SDK + d8 + JDK):
./apps/OpenComputerUseAndroid/agent/build.sh

# Run the zero-dependency Node.js MCP server:
ANDROID_SERIAL=emulator-5554 node ./apps/OpenComputerUseAndroid/mcp.mjs
```

## Tests

```bash
node --test apps/OpenComputerUseAndroid/android_runtime.test.mjs
```
