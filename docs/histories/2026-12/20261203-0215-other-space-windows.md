## [2026-12-03 02:15] | Task: 解析非活跃 app 在其他 Space 上的窗口

### 📥 User Query
> 用户在原生全屏 app 中工作时，在后台读取并操作位于其他 Space 的任意 app 窗口（含 Qt），不切换 Space、不抢焦点。

### 🛠 Changes Overview
**Scope:** `OpenComputerUseKit`

**Key Actions:**
- **[窗口发现]**: `SkyLightSPI.remoteTokenWindows` 按 element id 用 `_AXUIElementCreateWithRemoteToken` 找回窗口（元素自身是 AXWindow，或取其 `AXWindow` 属性），只取 standard window / dialog，跳过已 order out 的窗口；按 `window_id` 查找时找到即停。作为 `preferredFocusedWindow` 与 `windowElement(for:)` 的最后兜底。
- **[keep-alive]**: `keepVisible` 不固定不在任何显示器当前 Space 上的窗口；停靠到 agent display 前先释放固定（含 sheet 的窗口）。
- **[测试]**: 单元测试覆盖 keep-alive 的 Space 判断与释放；opt-in live 测试 `CrossSpaceAnyToolkitLiveTests.testNeverFocusedQtWindowOnAnotherSpaceResolvesAndTakesSkyClick`（需 `OPEN_COMPUTER_USE_QT_PROBE_PYTHON`）在 v1.1.6 上以 `cgWindowNotFound` 失败，本改动后通过。

### 🧠 Design Intent (Why)
`AXWindows` 只列当前 Space 的窗口；非活跃 app 的窗口若从未获得焦点，`AXFocusedWindow` 也为空，原有解析因此返回 `cgWindowNotFound`，默认恢复策略还会激活 app 并切换 Space，违背 ARCHITECTURE 中“其他 Space 的窗口不会触发 activate / raise”。macOS 26.6.2 实测：Notes、Calendar、Zoom、Activity Monitor 与 Qt Quick 窗口均如此。其他 Space 的窗口上方没有遮挡窗口，几何采样会误判为未遮挡，固定后 app 会停在 hidden 状态。

### 📁 Files Modified
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SkyLightSPI.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AccessibilitySnapshot.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/WindowOcclusionKeepAlive.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/ComputerUseService.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/OpenComputerUseKitTests.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/CrossSpaceAnyToolkitLiveTests.swift`
- `docs/ARCHITECTURE.md`, `docs/releases/feature-release-notes.md`, `skills/open-computer-use/references/usage.md`
