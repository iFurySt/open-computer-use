## [2026-12-29 19:30] | Task: 支持 KDE Wayland 的坐标操作与截图

### 🤖 Execution Context
* **Agent ID**: `opencode`
* **Base Model**: `Claude Opus 5.6`（第一轮实现）、`Claude Mythos 5.2`（第一轮审计和两轮修正）、`Grok 4.5`（第二轮审计）
* **Runtime**: `Fedora 45, KDE Plasma 6.8.4, Wayland`

### 📥 User Query
> 坐标点击不可用；先确认有没有更新，没有修复就找出原因并修好。随后：审计这份改动，把查出的问题修掉，再换一个模型审计一遍。

### 🛠 Changes Overview
**Scope:** `apps/OpenComputerUseLinux`、`scripts/node-repl`

**Key Actions:**
- **窗口位置**: 新增 `kwin.go`，用 KWin 脚本读取窗口位置、堆叠顺序和屏幕布局，结果经 `callDBus` 送回。
- **窗口匹配**: 先按 pid 匹配；KWin 里没有窗口属于该 pid 时（Flatpak 应用在 AT-SPI 总线上的 pid 属于 D-Bus 代理），改按唯一的同名标题匹配。GTK3 的坐标从阴影外沿算起，GTK4 和 Qt 从 client area 算起，按窗口尺寸区分。
- **输入**: 点击、拖拽和键盘输入前经 KWin 激活窗口，最小化的窗口会先还原。点击和拖拽的落点按读取应用时的窗口矩形算出；发送前用同一个矩形向 KWin 核对窗口当前的状态：窗口已关闭、不可见（仍然最小化或在别的桌面），或者已经不在这个矩形上（移动过、改过大小，或应用的前台窗口换了一个），都拒绝；落点上最上面的窗口必须是目标窗口或它自己进程的弹出菜单；GTK3 阴影边距不算窗口。滚轮不激活窗口，执行时重新读取窗口位置，核对不通过就改用翻页键。KWin 在运行却认不出目标窗口，或者脚本没有应答时，拒绝指针操作。
- **屏幕**: 落点不在任何已共享屏幕上时拒绝，不再落到第一个屏幕（portal 没有给出屏幕尺寸时除外）。拖拽在按下之前先核对整条路径：起点和终点必须在屏幕上，中途越出屏幕的点停在前一个点。这两项走的是各 Wayland 会话共用的 RemoteDesktop 路径，也影响 GNOME Wayland。
- **命中检查**: Wayland 上跳过 AT-SPI 屏幕坐标命中检查，因为 toolkit 不知道自己的屏幕位置。此项也影响 GNOME Wayland。
- **截图**: 窗口按 KWin 的窗口 id 识别，不按矩形。按逻辑像素裁切，只保留目标窗口和它自己的弹出菜单，其余涂黑。
- **没有截图时**: 原因写在快照的 `ScreenshotNote` 里，文本输出为 `Screenshot unavailable: <原因>` 一行，`include_ax=false` 时也保留；REPL 的 `getScreenshot()` 把这个原因带进抛出的错误。skill 的排障文档写明了这一行。

### 🧠 Design Intent (Why)
处理 #251。此前 Linux runtime 在 Wayland 上只从 GNOME Shell 读取窗口位置，所以在 KDE 上坐标操作全部被拒绝，截图也被静默省略。KWin 没有列出窗口的 D-Bus 方法，但脚本接口可用：`loadScript` 之后要对 `/Scripting/Script<N>` 调用 `run`。

第一轮实现按矩形挑选截图窗口，并且只核对调用方传入的矩形。审计中复现的问题：两个窗口矩形相同（例如都最大化）时，对下面那个窗口截图，返回的却是上面那个窗口的画面；对最小化窗口的滚轮落到了同一位置的另一个窗口；GTK3 阴影边距被当成窗口的一部分；`include_ax=false` 时截图缺失的原因丢失；拖拽路径经过两块屏幕之间没有屏幕的区域时，按下之后中途放开，却报告“未点击”。修正后，点击检查和截图遮罩用同一条规则：从上往下第一个盖住该点的窗口决定归属。

第二轮审计在修正后的代码里又查出两处，都在实机上复现了。一是落点按快照里的窗口矩形计算，核对用的却是窗口当前的位置：窗口在读取之后移动过，落点仍在窗口内，就点到窗口里的另一处（实测中对输入框的点击按下了按钮）。现在 `pointerReaches` 接收算出落点的那块矩形，KWin 这一路不再另存一份窗口位置。二是 KWin 在运行而脚本没有应答时，目标既没有窗口 id 也没有拒绝原因，指针输入不经核对就发出（实测点到了盖在上面的另一个窗口）。现在只有 `org.kde.KWin` 不在总线上，也就是别的 compositor 的会话，才沿用原来的路径。

### ✅ Validation
- `go vet`、`go test ./...`（113 个顶层测试）和 `node --test`（59 个）通过；针对上述问题的测试在修正前的代码上失败，修正后通过。`kwin_test.go` 里由测试代替 KWin 应答脚本，指针检查按实际调用路径测试。
- X11（Xvfb 容器）下 `scripts/run-linux-read-back-smoke.sh` 的四种模式全部通过，输出与上游 main 构建一致。
- 双屏（2560x1440 与 1920x1080）、100% 缩放下，用自建的 GTK3、GTK4、Qt 窗口实测：
  - 坐标单击（窗口类型：GTK3 header bar 窗口、带 KWin 标题栏的 GTK4 窗口、自带 header bar 的 GTK4 窗口、Qt 窗口）、双击、副屏单击。
  - 矩形相同的两个窗口：下面的不返回截图并写明原因；错开一半后，露出的一半正常，被盖住的一半为黑；置顶窗口盖住的落点被拒绝。
  - GTK3 阴影边距在截图里是黑的，边距内的点击被拒绝。
  - 对最小化窗口的滚轮不再落到同一位置的另一个窗口，改走激活后的翻页键。
  - GTK4 popover 和 Qt combo 列表出现在截图里，可以按坐标点击。
  - `type_text` 和 `press_key` 先激活后台窗口，再输入。
  - 起点在主屏下方、终点在副屏的拖拽，中途经过无屏幕区域，最后落在终点。
  - 读取之后移动窗口或改变窗口大小：坐标单击、按元素双击和拖拽都被拒绝并提示重新读取，重新读取后点击正常；滚轮自己读取窗口位置，照常送达。
  - 读取之后让 KWin 脚本无法送达（脚本文件所在的运行目录改为只读）：点击被拒绝，目标窗口和盖在上面的窗口都没有收到输入。
- 未实测：Chromium、Flatpak 应用、XWayland 应用、非 100% 缩放、GNOME Wayland，以及 Plasma 6.8.4 以外的版本。脚本用的是 KWin 6.0 文档里的 scripting API（`workspace.stackingOrder`、`screens`、`activeWindow`），更早的 Plasma 没有验证；脚本读取失败时，坐标操作和以前一样被拒绝。

### ⚠️ Known Limits
- Plasma 浮动面板的窗口矩形比它占用的区域高（实测 60 px 对 44 px）。最大化窗口最底部 16 px 在截图里是黑的，那里的坐标点击会被拒绝。
- 遮挡判断依据 KWin 的堆叠顺序。窗口最小化之类的 compositor 动画进行期间，画面可能与它不一致。
- 弹出菜单按进程判断归属：同一进程另一个窗口的菜单也算目标窗口自己的。

### 📁 Files Modified
- `apps/OpenComputerUseLinux/kwin.go`
- `apps/OpenComputerUseLinux/kwin_test.go`
- `apps/OpenComputerUseLinux/actions.go`
- `apps/OpenComputerUseLinux/backend.go`
- `apps/OpenComputerUseLinux/clicks.go`
- `apps/OpenComputerUseLinux/desktop.go`
- `apps/OpenComputerUseLinux/doctor.go`
- `apps/OpenComputerUseLinux/fieldcheck.go`
- `apps/OpenComputerUseLinux/focusgate.go`
- `apps/OpenComputerUseLinux/main.go`
- `apps/OpenComputerUseLinux/main_test.go`
- `apps/OpenComputerUseLinux/portal_input.go`
- `apps/OpenComputerUseLinux/portal_input_test.go`
- `apps/OpenComputerUseLinux/snapshot.go`
- `scripts/node-repl/open-computer-use-repl.mjs`
- `scripts/node-repl/open-computer-use-repl.test.mjs`
- `skills/open-computer-use/references/troubleshooting.md`
