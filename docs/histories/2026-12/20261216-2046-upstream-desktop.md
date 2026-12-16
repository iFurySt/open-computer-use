# 2026-12-16 桌面运行时同步

用户要求接入上游优先修复，并移除客户端未使用的虚拟屏。来源和选择见[执行计划](../../exec-plans/completed/20261216-upstream.md)。

- 从 SwiftPM、macOS 运行时、SDK、协议 schema 和 Go 能力发现中移除虚拟屏和窗口停放。旧 SDK 参数返回 INVALID_ARGUMENT。保留后台窗口遮挡维护、AppKit 窗口恢复和 Locked Use。
- 更新 LockedUseBrokerCoordinator 的未授权孤立租约清理和 Guardian 重连恢复。改进 AX 点击与焦点、Chrome 页面树首次访问、Spotlight 属性读取和光标队列。
- Windows runtime.ps1 和 sdk.ps1 增加输入前进程完整性与窗口响应检查、UIA 操作验证及子窗口拖拽。Windows CLI/MCP 新增 list_windows 和弹窗归属识别。Linux 在 cli_engine.go、sdk.go 和共享 AT-SPI 操作层检查坐标与离屏标记。
- MCP 的取消通知可在串行工具调用期间读取，排队中的请求可撤销，已开始的动作不重放。Go 端共享 packages/runtime-go/mcp_transport.go。

## 本地验证

- Swift 全套 602 项，19 项跳过，最终无失败。首次 Spotlight 两次扫描记录差异未稳定复现，定向和全套复测通过。7 项独立 AppKit 实测通过，包含保存面板、焦点、文本和强杀恢复。工具 smoke 通过。
- 隔离 Chrome 首屏验证改为匹配 AX 角色与名称，适配中文系统。曾有一轮耗时 1026 ms，超过 1 秒阈值。保留阈值，复测 5 轮为 261、162、197、197、297 ms，均找到页面按钮。10 次光标动画提交最大阻塞 0.09 ms。
- SDK 类型检查、114 项 SDK 测试、10 项 macOS 原生协议测试、7 项发布回归通过。macOS app 使用 ad-hoc 签名。macOS 和 Linux Go 实现的 MCP stdio smoke 通过。
- Windows、Linux 和 runtime-go 在 macOS 上通过 Go 竞态测试。Linux 测试使用规范临时目录，避免 macOS 的路径别名。Windows amd64/arm64 测试二进制交叉编译通过。PowerShell 生产函数使用模拟 Win32/UIA 验证。
- 未在 Windows/Linux 真实桌面执行，也未安装 Locked Use 特权组件或执行完整锁屏循环。未发布。
