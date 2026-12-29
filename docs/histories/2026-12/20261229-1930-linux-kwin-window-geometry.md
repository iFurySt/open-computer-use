## [2026-12-29 19:30] | Task: 支持 KDE Wayland 的坐标操作与截图

### 🤖 Execution Context
* **Agent ID**: `the assistant`
* **Base Model**: `Claude Opus 5.6`
* **Runtime**: `Fedora 45, KDE Plasma 6.8.4, Wayland`

### 📥 User Query
> 坐标点击不可用；先确认有没有更新，没有修复就找出原因并修好。

### 🛠 Changes Overview
**Scope:** `apps/OpenComputerUseLinux`

**Key Actions:**
- **窗口位置**: 新增 `kwin.go`，用 KWin 脚本读取窗口位置、堆叠顺序和屏幕布局，结果经 `callDBus` 送回。
- **窗口匹配**: 先按 pid，再按唯一标题（Flatpak 应用在无障碍总线上的 pid 属于 D-Bus 代理）。GTK3 的坐标从阴影外沿算起，GTK4 和 Qt 从 client area 算起，按窗口尺寸区分。
- **输入**: 点击前经 KWin 激活窗口，并拒绝窗口外或被遮挡的落点。落点所在屏幕未共享时拒绝，不再落到第一个屏幕。
- **命中检查**: Wayland 上跳过 AT-SPI 屏幕坐标命中检查，因为 toolkit 不知道自己的屏幕位置。此项也影响 GNOME Wayland。
- **截图**: 按逻辑像素裁切，遮挡部分涂黑；没有截图时在文本里写明原因。

### 🧠 Design Intent (Why)
处理 #251。Linux runtime 只从 GNOME Shell 读取窗口位置，所以在 KDE 上坐标操作全部被拒绝，截图也被静默省略。KWin 没有列出窗口的 D-Bus 方法，但脚本接口可用：`loadScript` 之后要对 `/Scripting/Script<N>` 调用 `run`。

### ✅ Validation
- `go vet` 与 `go test ./...` 通过。
- 双屏、100% 缩放下实测：GTK3、GTK4、Qt（KCalc）单击；副屏双击；拖动；窗口外的点被拒绝；完全被遮挡的窗口不返回截图。
- 未实测：Chromium、Flatpak 应用、非 100% 缩放、GNOME Wayland。

### 📁 Files Modified
- `apps/OpenComputerUseLinux/kwin.go`
- `apps/OpenComputerUseLinux/kwin_test.go`
- `apps/OpenComputerUseLinux/backend.go`
- `apps/OpenComputerUseLinux/desktop.go`
- `apps/OpenComputerUseLinux/doctor.go`
- `apps/OpenComputerUseLinux/focusgate.go`
- `apps/OpenComputerUseLinux/portal_input.go`
- `apps/OpenComputerUseLinux/snapshot.go`
