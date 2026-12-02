## [2026-12-03 12:00] | Task: macOS 严格后台模式

### 📥 User Query
> 宿主需要保证 computer use 永远不移动用户的焦点或 Space。

### 🛠 Changes Overview
**Scope:** `OpenComputerUseKit`

**Key Actions:**
- **[开关]**: `OPEN_COMPUTER_USE_STRICT_BACKGROUND=1`（默认关闭，行为不变），加入 app-agent 转发的环境变量列表。
- **[行为]**: snapshot 不做 unhide / activate / `open -b` / raise 恢复；元素点击不走 raise + main + focus 兜底；全局指针准备不激活 app；`agent_display` 拒绝无法还原到原 Space 的窗口（该 app 还有其他 Space 的窗口时）。
- **[测试]**: 单元测试覆盖开关解析与转发；opt-in live 测试 `testStrictBackgroundKeepsOtherSpaceWindowsInPlaceAndNeverActivates`。

### 🧠 Design Intent (Why)
默认的激活恢复贴近官方 runtime，予以保留；与 Windows 的 `OPEN_COMPUTER_USE_WINDOWS_ALLOW_*` 一样由宿主显式选择。默认的 `restore` 在 app 还有其他 Space 窗口时只能还原 frame，窗口会落到用户当前 Space；严格模式下因此改为原地操作。

### 📁 Files Modified
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/BackgroundPolicy.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AccessibilitySnapshot.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/InputSimulation.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ImageCaptureConfig.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/OpenComputerUseKitTests.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/CrossSpaceAnyToolkitLiveTests.swift`
- `docs/configuration.md`, `docs/ARCHITECTURE.md`, `docs/releases/feature-release-notes.md`
