## [2026-12-11 19:17] | 修复 Windows SDK 窗口选择

### 用户诉求

修复文件资源管理器被绑定到 1×1 辅助窗的问题。选窗规则适用于所有 Windows 应用。macOS、Windows 和 Linux 都支持列窗和显式指定窗口。

### 实现与验证

- SDK 从进程的可见顶层窗口中排除任一边长不超过 1 像素的候选。普通进程优先使用合格的主窗口，其次使用首个合格候选。托管应用继续按 frame HWND 区分。
- PowerShell 回归覆盖退化主窗口、主窗口不在可见候选中、没有合格窗口、可用主窗口优先，以及多个托管应用并存。
- 新增 `listWindows` 与 `getAppState({ windowId })`。窗口 ID 限于应用会话，动作回读沿用原窗口。
- Windows 和 Linux 双窗 fixture 覆盖显式观察、动作回读和窗口关闭。Linux 同名窗仍可通过 AT-SPI 观察和执行语义动作，无法唯一匹配显示窗口时拒绝截图和全局输入。
- macOS 复用 AX 窗口和已有的 CGWindowID 观察路径。签名开发版通过真实双窗列窗、按 ID 观察、截图和失效 ID 验收。
- 实测发现 Swift 与 Go 的协议响应漏报 `windowSelection`，已补齐并增加能力返回回归测试。
- 真实 Windows 11 文件资源管理器待验收。

### 主要文件

- `apps/OpenComputerUseWindows/sdk.ps1`
- `scripts/tests/windows-sdk-observation.test.ps1`
