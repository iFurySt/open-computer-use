## [2026-12-12 16:02] | 三端支持防止空闲睡眠

### 执行环境

Codex（GPT-6），macOS 本地开发，Linux 容器验证。

### 用户诉求

先实现 Sleep Prevention，将 System Wake-up 留作后续演进。用户进一步要求通过 ocu config 持久化开关，默认关闭。之后要求加入 Amphetamine 式合盖保护，并检查 Windows 和 Linux 的可用机制。

### 改动和动机

- 增加 `keep-awake [--seconds N]` 前台命令和可选的原生 MCP 环境开关 `OPEN_COMPUTER_USE_KEEP_AWAKE=1`。默认不申请，允许锁屏、熄屏。进程级生命周期让用户可以单独限时使用，也允许宿主覆盖等待任务的间隔。
- macOS 在代理端持有系统空闲断言，Windows 固定调用线程设置和恢复执行状态，Linux 通过 logind 获取 sleep 锁。申请失败时报告错误退出，不改变全局设置或 MCP 工具列表。仅开启空闲保活时，合盖仍由平台决定，Linux 也可能阻止手动挂起。
- 同步 CLI 帮助、双语 README、架构、可靠性和 skill 用法。
- 加入 `power.keepAwake` 布尔配置。三端原生 MCP 在启动时直接读取配置文件，允许环境变量 `1` / `true` 和 `0` / `false` 优先覆盖，设置可在 npm CLI 查看、保存和重置。

- 合盖保护单独使用 `power.preventLidSleep`、`OPEN_COMPUTER_USE_PREVENT_LID_SLEEP` 或独立命令的 `--prevent-lid-sleep`。macOS 使用非特权子进程、内核合盖接口和共享文件锁管理首个申请、最后退出及崩溃恢复。Linux 申请 logind 的 handle-lid-switch。Windows 检查当前计划中两种电源的合盖策略，因为线程保活无法覆盖用户设置的合盖动作，不强改电源计划。
- 两项默认关闭。合盖保护不提供唤醒或桌面会话保证。macOS 的共享位与第三方工具、其他用户或电源切换存在冲突风险，未引入 Power Protect。

### 主要文件

- `scripts/node-repl/ocu-config.mjs`、`docs/configuration.md`、`docs/configuration.zh-CN.md`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/OpenComputerUseCLI.swift`
- `apps/OpenComputerUse/Sources/OpenComputerUse/OpenComputerUseMain.swift`、`SleepPrevention.swift` 和 `LidSleep.swift`
- `apps/OpenComputerUseWindows/sleep_request_windows.go`、`apps/OpenComputerUseLinux/sleep_request.go` 及两个 runtime 的 `main.go` 和 `keep_awake.go`
- `scripts/node-repl/open-computer-use-cli.mjs`、`scripts/tests/macos-keep-awake-smoke.py`、`scripts/tests/macos-lid-sleep-smoke.py`、`apps/OpenComputerUseWindows/lid_windows.go`

### 验证

Swift 526 项，12 项跳过，0 失败。Node 53 项通过。两个 Go 模块测试和 vet 通过，Windows / Linux 的 amd64 和 arm64 二进制及测试均可交叉编译。macOS 直连 CLI 用 pmset 实测超时、终止、MCP 默认关闭、配置开启、环境覆盖和 EOF 清理。使用临时 XDG 目录验证 npm CLI 保存后原生 MCP 申请断言，reset 后值恢复 false。Linux 容器使用私有 D-Bus 与模拟 logind 验证 sleep、handle-lid-switch 和组合锁释放；缺少系统总线时，配置开启会明确报错，环境变量 0 可关闭请求。

macOS 普通用户开盖实测内核调用被接受，双进程持有、主进程 SIGKILL、SIGTERM、MCP EOF、限时结束、守护进程故障时另一持有者继续运行。回归检查了进程、共享锁和错误输出，未物理合盖。未实测 Windows 电源计划读取和电源请求、Linux 真实桌面挂起、签名 app 代理、锁屏或插拔电源。
