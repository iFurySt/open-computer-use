# 配置

[English](configuration.md) | [简体中文](configuration.zh-CN.md)

配置文件默认在 `~/.config/ocu/config.json`，可以直接编辑。如果文件还不存在，可以创建一个。下面是默认配置：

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

环境变量优先于配置文件，未设置时使用默认值。`image` 仅用于 macOS，在下次截图时生效。`power.keepAwake` 适用于 macOS、Windows 和 Linux，在原生 MCP 进程启动时读取。可用 `OPEN_COMPUTER_USE_CONFIG_FILE` 指定绝对文件路径，或用 `XDG_CONFIG_HOME` 指定包含 `ocu/config.json` 的目录。

## MCP 防止空闲睡眠

```bash
ocu config set power.keepAwake true
ocu config get power.keepAwake
```

修改后重启 MCP 服务。设置为 `false` 可关闭，`ocu config reset power.keepAwake` 可恢复默认值。用 `ocu config list --json` 查看当前环境中的值及来源。服务器进程的 `OPEN_COMPUTER_USE_KEEP_AWAKE` 可以强制开启（`1` 或 `true`）或关闭（`0` 或 `false`）。

保活持续到进程退出，包括任务间隔。屏幕仍可锁定和熄灭，合盖可能触发睡眠。Linux 需要 logind，也可能阻止手动挂起。独立的 `ocu keep-awake` 命令始终按显式请求执行。

## 合盖时保持运行（可选）

在通风的桌面上使用，放入电脑包前请结束保活。仅开启 `power.preventLidSleep` 时，系统仍可因空闲而睡眠。要同时请求两种保护，请运行以下命令，再重启 MCP。

```bash
ocu config set power.keepAwake true
ocu config set power.preventLidSleep true
```

仅本次使用可以运行 `ocu keep-awake --prevent-lid-sleep --seconds 3600`。省略时间时持续到进程退出。独立命令只认命令行参数。MCP 的 `OPEN_COMPUTER_USE_PREVENT_LID_SLEEP` 支持 `1` / `true` 和 `0` / `false`，优先于文件。用 `ocu config reset power.preventLidSleep` 并重启 MCP 可恢复默认关闭，已有进程要退出才会释放请求。

- **macOS（实验性）**。首次申请时打开机盖，先结束 Amphetamine 等工具的保活会话。OCU 使用 macOS 底层合盖接口，无需 sudo。已检测到合盖睡眠被禁用、存在活跃的 Amphetamine 断言或没有可用机盖时拒绝接管。请勿并用其他合盖工具。系统更新或切换电源可能让请求失效。退出最后一个持有进程后，若仍合盖，系统可能立即睡眠。
- **Linux**。通过 systemd-logind 的 `handle-lid-switch` 锁阻止 logind 处理合盖。桌面环境仍可能自行处理合盖，包含锁屏和挂起。合盖前按需手动锁屏。
- **Windows**。如果当前计划接电和电池两项合盖动作均为“不采取任何操作”，直接沿用。否则 OCU 复制当前电源计划，只在副本中将两项设为“不采取任何操作”并切换到副本。同一用户的实例共享该副本，最后一个退出时恢复原计划并删除副本。期间主动切换到其他计划会保留你的选择。请勿重命名或编辑临时计划。若突然断电，恢复可能推迟到下一次运行原生 `mcp`、`keep-awake` 或 `doctor`。系统或组策略拒绝时会报错，不自动提权。

请求失败时命令或 MCP 启动失败。请求成功不保证合盖后的桌面可用，也不会唤醒已睡眠的设备。

## 命令行配置

也可以通过 `ocu config` 来配置，修改会保存到上面的文件里：

```bash
# 查看配置
ocu config

# 改成 JPG
ocu config set image.format jpg

# 查看某一项
ocu config get image.format

# 恢复默认（如果有 ENV，仍优先使用 ENV）
ocu config reset image.format

# 查看配置文件路径
ocu config path
```

`ocu` 也可以换成 `open-computer-use`。

## 配置项

| 配置项 | 默认值 | 说明 | 命令示例 |
| --- | --- | --- | --- |
| `power.keepAwake` | `false` | 在 MCP 进程运行期间防止空闲睡眠。重启服务后生效。 | `ocu config set power.keepAwake true` |
| `power.preventLidSleep` | `false` | 请求合盖保护。Windows 按需启用临时电源计划。 | `ocu config set power.preventLidSleep true` |
| `image.format` | `png` | 输出格式，可选 `png`、`jpg`、`webp`。WebP 为无损编码。 | `ocu config set image.format webp` |
| `image.jpegQuality` | `0.8` | JPG 质量，范围 `0–1`，只影响 JPG。 | `ocu config set image.jpegQuality 0.9` |
| `image.maxLongEdgePixels` | `1280` | 图片长边上限，单位像素，范围 `1–16384`，整数。设为 `null` 关闭限制。 | `ocu config set image.maxLongEdgePixels 1920` |
| `image.scaleDownAfterMaxSize` | `true` | 超过长边上限时，`true` 等比例缩小，`false` 丢弃截图。 | `ocu config set image.scaleDownAfterMaxSize false` |
| `image.discardBelowPixelCount` | `64` | 宽 × 高小于此值时丢弃，等于时保留。范围 `0–268435456`，整数；`0` 关闭过滤。比如 `4096` 就是 `64×64` 的面积。缩小后的图片也会检查。 | `ocu config set image.discardBelowPixelCount 4096` |
| `image.captureTimeout` | `5` | ScreenCaptureKit 后备截图的超时，单位秒，范围 `0.01–300`。 | `ocu config set image.captureTimeout 10` |
