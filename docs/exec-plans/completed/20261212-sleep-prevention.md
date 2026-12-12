# 三端防止空闲睡眠

## 目标和边界

用户希望先做 Sleep Prevention，后续再考虑 System Wake-up。提供独立的前台 keep-awake 与原生 MCP 进程级开关。默认不申请，不改电源策略、不模拟输入、不要求常亮或解锁。不接管合盖事件，不实现睡后唤醒。

## 决策和风险

- 2026-12-12：CLI 负责持有请求。macOS 在代理端持有，避免常驻 app agent 延长生命周期。MCP 使用 OPEN_COMPUTER_USE_KEEP_AWAKE=1，包含从 JS 启动的原生进程，不改变工具协议。
- 采用 IOKit 系统空闲断言、Windows 线程级执行状态、Linux logind sleep inhibitor。Linux 可能影响手动挂起，文档标明；合盖、电量和平台策略可优先。申请失败明确报错。进程结束由系统回收，正常路径主动释放。
- 单独命令支持 --seconds，超时或进程退出后恢复。回退方式为结束持有进程并移除开关。

## 进度与验证

- [x] 核实 CLI、代理、平台 API 和既有 Locked Use 显示器保活边界。
- [x] 实现三端及 npm 帮助，验证参数、默认关闭、失败路径及清理。
- [x] Swift、Go、Node 测试与目标平台交叉构建。在 macOS 用 pmset 核对真实断言、超时、退出、MCP EOF，不操作锁屏或睡眠。
- [x] 同步使用说明、架构和 history，记录实测边界。

验证范围和已知限制见[变更记录](../../histories/2026-12/20261212-1602-sleep-prevention.md)。System Wake-up 另行评估定时唤醒和网络唤醒，分开验证机器恢复、进程可运行和桌面可用。

## 持久化配置补充

- [x] 2026-12-12：按用户补充要求，在同一配置文件加入布尔项 `power.keepAwake`，默认 false。三端原生 MCP 启动时按环境变量、文件、默认值的顺序解析。保留独立命令行为。
- [x] 验证配置读写与来源、显式关闭、非法值和原生进程启动，同步使用说明与 history。

## 合盖防休眠扩展

- 2026-12-12：用户要求加入合盖模式。新增独立的 `power.preventLidSleep` 和 `OPEN_COMPUTER_USE_PREVENT_LID_SLEEP`，默认关。MCP 独立解析两个选项，独立命令用 `--prevent-lid-sleep` 同时申请两者。先前“不接管合盖”的范围只适用于默认的空闲保活。
- macOS 的 kPMSetClamshellSleepState 是共享内核状态。使用同一二进制的非特权子进程持有，管道断开或主进程死亡时恢复，文件锁协调并发。避免接管已禁用合盖睡眠的机器和活跃的 Amphetamine。无法保证与并发第三方写入者或电源切换兼容，不启用 Power Protect。
- Linux 增加 logind handle-lid-switch。Windows 普通线程执行状态不覆盖系统合盖操作，只读核查接电和电池动作，避免修改持续生效的策略。无唤醒、提权或常驻安装。
- [x] 接入 Native、npm 和配置，覆盖参数、独立开关和申请失败。
- [x] 模拟共享状态和恢复、验证跨进程清理、三端构建与 Linux 私有总线。仅开盖短时验证 macOS，不锁屏、不休眠。
- [x] 更新说明、限制和变更记录。
