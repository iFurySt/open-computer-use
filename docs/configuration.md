# Configuration

[English](configuration.md) | [简体中文](configuration.zh-CN.md)

The config file defaults to `~/.config/ocu/config.json`. You can edit it directly, or create it if it doesn't exist. Here are the defaults:

```json
{
  "power": {
    "keepAwake": false,
    "preventLidSleep": false
  },
  "image": {
    "format": "png",
    "jpegQuality": 0.8,
    "maxLongEdgePixels": 1280,
    "scaleDownAfterMaxSize": true,
    "discardBelowPixelCount": 64,
    "captureTimeout": 5
  }
}
```

Environment variables take priority over the file, followed by defaults. The macOS `image` settings apply on the next capture. On macOS, Windows and Linux, native MCP reads `power.keepAwake` at startup. Use `OPEN_COMPUTER_USE_CONFIG_FILE` for an absolute file path or `XDG_CONFIG_HOME` for the directory containing `ocu/config.json`.

## Prevent idle sleep during MCP sessions

```bash
ocu config set power.keepAwake true
ocu config get power.keepAwake
```

Restart the MCP server after changes. Set the value to `false` to disable it or run `ocu config reset power.keepAwake` to restore the default. Use `ocu config list --json` to see the effective value and source in the current environment. The server's `OPEN_COMPUTER_USE_KEEP_AWAKE` overrides the file with `1` or `true` to enable, `0` or `false` to disable.

The request lasts until process exit, including time between tasks. The screen can lock or turn off, and closing the lid may still cause sleep. Linux requires logind and may also block manual suspend. The standalone `ocu keep-awake` command always makes an explicit request.

## Keep running with the lid closed (optional)

Use the laptop on a ventilated surface and stop protection before putting it in a bag. Idle sleep can still occur with only `power.preventLidSleep` enabled. To request both protections, run the following commands and restart MCP.

```bash
ocu config set power.keepAwake true
ocu config set power.preventLidSleep true
```

For one session run `ocu keep-awake --prevent-lid-sleep --seconds 3600`. Without a duration the command runs until stopped. The standalone command uses only its flags. For MCP, `OPEN_COMPUTER_USE_PREVENT_LID_SLEEP` overrides the file with `1` / `true` or `0` / `false`. Run `ocu config reset power.preventLidSleep` and restart MCP to return to the default. Existing holders must exit to release their requests.

- **macOS (experimental)**. Start with the lid open and end any active Amphetamine session. OCU uses a low-level macOS lid control without sudo. It declines the first request if it detects disabled lid sleep, an active Amphetamine assertion or no usable lid. Avoid running other lid utilities concurrently. OS updates or switching power sources may invalidate the request. Releasing the last request with the lid closed can put the Mac to sleep immediately.
- **Linux**. The `handle-lid-switch` inhibitor prevents systemd-logind from handling the lid. The desktop may handle locking or suspend independently. Lock the screen manually if needed.
- **Windows**. If both lid actions already say “Do nothing”, OCU keeps the active plan. Otherwise it duplicates the plan, sets both lid actions to “Do nothing” on the copy and activates it. Instances under the same user share the copy. The last exit restores the original and removes the copy. Selecting a different plan takes precedence. Avoid renaming or editing the temporary plan. After a power loss, recovery may wait until the next native `mcp`, `keep-awake` or `doctor` launch. OCU reports policy errors without requesting elevation.

A failed request stops CLI or MCP startup with an error. Successful requests do not guarantee desktop access after lid closure or wake a sleeping computer.

## Configure from the command line

You can also use `ocu config`. Changes are saved to the file above:

```bash
# View settings
ocu config

# Switch to JPG
ocu config set image.format jpg

# Read one setting
ocu config get image.format

# Restore the default (ENV overrides still take priority)
ocu config reset image.format

# Show the config file path
ocu config path
```

You can use `open-computer-use` in place of `ocu`.

## Settings

| Setting | Default | Description | Example command |
| --- | --- | --- | --- |
| `power.keepAwake` | `false` | Prevent idle sleep while MCP runs. Restart the server to apply. | `ocu config set power.keepAwake true` |
| `power.preventLidSleep` | `false` | Request lid protection. Windows uses a temporary power plan if needed. | `ocu config set power.preventLidSleep true` |
| `image.format` | `png` | Output format: `png`, `jpg` or `webp`. WebP is lossless. | `ocu config set image.format webp` |
| `image.jpegQuality` | `0.8` | JPG quality, from `0` to `1`. Only affects JPG. | `ocu config set image.jpegQuality 0.9` |
| `image.maxLongEdgePixels` | `1280` | Maximum long edge in pixels. Integer `1–16384`; `null` disables the limit. | `ocu config set image.maxLongEdgePixels 1920` |
| `image.scaleDownAfterMaxSize` | `true` | If the long edge exceeds the limit, `true` resizes proportionally and `false` omits the screenshot. | `ocu config set image.scaleDownAfterMaxSize false` |
| `image.discardBelowPixelCount` | `64` | Omit when width × height is below this value; equality is retained. Integer `0–268435456`; `0` disables filtering. For example, `4096` is the area of `64×64`. Resized images are checked too. | `ocu config set image.discardBelowPixelCount 4096` |
| `image.captureTimeout` | `5` | ScreenCaptureKit fallback capture timeout, in seconds. Range `0.01–300`. | `ocu config set image.captureTimeout 10` |
