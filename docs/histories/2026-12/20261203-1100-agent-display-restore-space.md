## [2026-12-03 11:00] | Task: agent display 把其他 Space 的窗口还原回原 Space

### 📥 User Query
> 停靠到 agent display 的窗口来自其他 Space，restore 后却出现在用户当前 Space，与文档“移回原位置与原 Space”不符。

### 🛠 Changes Overview
**Scope:** `OpenComputerUseKit`

**Key Actions:**
- **[记录]**: `AgentDisplay.park` 记录窗口所在的其他 Space（仅当窗口只在一个非当前 Space 上）。
- **[还原]**: `restore` 在该 app 其余已显示且未停靠的窗口都已在原 Space 时，先 `SkyLightSPI.assignProcess(pid, toSpace:)`（`SLSProcessAssignToSpace`），再还原 frame，结束后分配为 0 清除。
- **[测试]**: opt-in live 测试 `testWindowParkedFromAnotherSpaceIsRestoredToThatSpace`；live 测试在当前为全屏 Space 时改用两个普通 Desktop。

### 🧠 Design Intent (Why)
仅还原 frame 时，WindowServer 把窗口放到显示器当前 Space。macOS 26.6.2 实测：v1.1.6 上从 Desktop 1 停靠的 TextEdit 窗口还原到了用户所在的 Desktop 2。逐窗口移动 Space 的 SPI 在 macOS 26+ 被禁止，`SLSProcessAssignToSpace` 未被限制但移动进程的全部窗口，因此只在不会带走其他窗口时使用；清除分配后新窗口照常在当前 Space 打开。

### 📁 Files Modified
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/AgentDisplay.swift`
- `packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SkyLightSPI.swift`
- `packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/CrossSpaceAnyToolkitLiveTests.swift`
- `docs/ARCHITECTURE.md`, `docs/releases/feature-release-notes.md`
