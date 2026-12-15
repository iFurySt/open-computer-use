# 架构总览

这个仓库当前已经从模板收敛成一个本地 `computer-use` 项目。主线仍是 Swift 实现的 macOS automation MCP server，同时新增了实验性的 Windows 和 Linux runtime，用独立 Go 二进制暴露原有 9 个 Computer Use tools；macOS 增加 `query` / `select_text`，共 11 个。

正式产品身份为 **Cherry Computer Use**：macOS Bundle ID `com.cherryai.cherrystudio.computer-use`，开发版为 `.dev`。SDK 由 Changesets 管理版本，并随同版本六个平台后端包发布到 Cherry scope，CLI workspace 为 private，暂不公开发布，见 [发布指南](releases/RELEASE_GUIDE.md)。

## 当前目录结构

- `packages/sdk` / `protocol`
  TypeScript SDK 客户端和独立的版本化协议 schema。三端 `serve --stdio` 已实现生命周期、应用发现和结构化观察；macOS 的八种动作（新增 `selectText`）与 Windows 的七种动作复用现有引擎，Linux 与 CLI/MCP 共用原生 AT-SPI/X11 引擎，语义动作默认可用，其余动作需显式 `allowGlobalInput`，在 X11 以及 Wayland 的 Sway/Hyprland 上可用（其他 Wayland 合成器只有键盘）。Windows 11 ARM64 与 Linux X11 已通过真实 SDK GUI 测试；macOS 生命周期、独立 AppKit 查询/文本选择/输入，以及签名 SDK 的真实 PNG/JPEG/WebP 窗口截图已验证；跨 Space 和 SCK 专属回退路径仍需独立验收。macOS 显式权限申请及 Cherry 本地权限入口已接通；六个平台 npm 包通过自动安装/启动矩阵验收；Linux Wayland 输入与完整平台验收尚未完成。使用和边界见 [SDK README](../packages/sdk/README.md)。Windows/Linux 共用 [runtime-go](../packages/runtime-go/README.md)，macOS 使用独立 Swift session 与任务私有 app agent；现有 CLI/MCP 路径保持独立。Windows/Linux 共用 [runtime-go](../packages/runtime-go/README.md) 的 `webcdp` 子包处理 Chromium/Electron 页面输入（CDP：`Input.insertText` / `Input.dispatchKeyEvent`），平台 driver 只提供 `(pid, 窗口标题)`；macOS 用 Swift 镜像同一契约（`WebCDPInput.swift`，`URLSessionWebSocketTask`）。快照的 `inputChannel` 字段报告该窗口实际使用的输入通道（`accessibility` 或 `page`），由 `InputChannelDriver` / `AppControl.webCDP` 在 observe 时填写。
  SDK 的 `listWindows({ appSessionId })` 在三端返回可传给 `getAppState({ windowId })` 的窗口 ID。macOS 保留现有 CGWindowID，由应用的 AX 窗口提供标题。Linux 用会话内 AT-SPI 引用识别窗口，截图和全局输入仍要求显示后端能唯一匹配 PID 与标题。
  协议 v2 已实现任务内每应用控制上下文、状态查询与原生停止；观察/动作必须绑定应用会话。Cherry 控制归属、用户停止状态、Tray 与软件光标尚未接入；资源归属及验收顺序见 [runtime 设计](design-docs/computer-use-runtime.md)。
- `experiments/LinuxNativeProbe/`
  Go 直接接入 AT-SPI D-Bus/X11 的隔离原型，已在无 Python 的 Linux 容器内完成 GTK 计数按钮操作与窗口截图；独立 probe 保留实验边界，同一容器另运行已接入的 Linux SDK 桌面测试；不证明 Wayland 支持。复现步骤见 [实验说明](../experiments/LinuxNativeProbe/README.md)。
- `apps/OpenComputerUse`
  主入口，负责 `mcp`、`doctor`、`list-apps`、`snapshot`、`call`、`turn-ended` 等 CLI 命令，以及 `-h` / `--help` / `-v` / `--version` 这类全局参数；不带参数启动时会先检查权限，只有缺失时才进入无 Dock 图标的 app 模式权限引导窗口，`doctor` 也只会在检测到缺失权限时拉起这套 onboarding UI。
- `apps/OpenComputerUseFixture`
  本地 GUI fixture app，用来承载低风险、可预测的点击/输入/滚动/拖拽验证路径。
- `apps/OpenComputerUseSmokeSuite`
  端到端 smoke runner，会拉起 fixture 和 MCP server，并通过 JSON-RPC 检查 11 个 tools 的注册，执行原有 9 个工具和 `select_text` 的 fixture 回归；同时也支持单独的 visual cursor idle smoke，用跨进程 observation file 断言等待下一次 move 时是 anchored tip + tiny rotate wobble，而不是横向漂移。
- `apps/OpenComputerUseWindows`
  实验性 Windows runtime。它不依赖 Swift 或 `.app` bundle，Go CLI/MCP 入口会嵌入 PowerShell UI Automation bridge，构建产物是 `open-computer-use.exe`，并随已有 npm 包的 `dist/windows/<arch>/` bundled artifacts 分发。
  SDK 的 `sdk.ps1` 复用 `runtime.ps1` 的树记录和 `Invoke-Operation` 动作分发，仅保留会话目标校验、窗口截图和错误协议；不再维护只支持点击的平行实现。共享 Go 层通过可选 `ActionDriver` 接入动作；Linux 的全局输入受 `allowGlobalInput` 约束。SDK 输入固定 UTF-8，解析失败返回无副作用错误；未知执行结果仍禁止后续桌面操作。
- `apps/OpenComputerUseLinux`
  实验性 Linux runtime。它不依赖 Swift 或 `.app` bundle；SDK `serve` 与 CLI/MCP 共用 `internal/desktop` 中的 Go AT-SPI/X11 引擎，运行时不需要 Python 或 cgo。构建产物是 `open-computer-use`，并随已有 npm 包的 `dist/linux/<arch>/` bundled artifacts 分发。
- `packages/OpenComputerUseKit`
  核心库，包含：
  - MCP stdio transport 与 tool registry
  - app discovery
  - Accessibility / 窗口 snapshot
  - 键鼠输入模拟
  - software cursor overlay
  - fixture test bridge
  - 后台窗口恢复子进程：同一可执行文件的内部入口，继承管道断开后恢复登记过的窗口位置和遮挡状态；无持久窗口记录。
- `packages/LockedUseNative` / `experiments/LockedUse`
  可选锁屏保护的原生签名/身份校验、Broker、Guardian、installer 与认证插件源码；由 Cherry app 构建脚本捆绑，用户另行安装和验证。
- `packages/OpenComputerUseVirtualDisplayShim`
  macOS 虚拟屏桥接；任务显式启用。恢复进程持有独立显示器子进程，应用会话停止时先恢复窗口，最后一个停放窗口恢复后结束显示器进程并确认屏幕移除。
- `experiments/CursorMotion`
  独立的 Swift cursor motion lab，用于试验 `Bezier + arc + spring` 参数模型、调参 UI 和独立渲染，不直接耦合主 MCP runtime。
- `experiments/StandaloneCursor`
  新的独立 Swift cursor viewer，直接复用 `scripts/cursor-motion-re/official_cursor_motion.py` 里收敛出来的候选路径、score 与 raw spring timeline，用来观察更贴近 binary lift 的表现。
- `scripts/`
  仓库级自动化命令，包括 smoke test、`.app` 打包入口、Windows `.exe` / Linux binary 构建入口、npm 分发脚本，以及 `scripts/computer-use-cli/` 这个用于探测官方 bundled `computer-use` 的 Go helper。
- `skills/`
  面向 agent runtime 的可安装 skill。当前 `skills/open-computer-use/SKILL.md` 只作为轻量入口和目录，安装、MCP/CLI 使用、排障等细节拆到相邻 `references/` 文件里按需加载；`scripts/package-skill.sh` 负责校验并打包 `.zip` / `.skill` 制品。
- `docs/`
  逆向分析、执行计划、history 和项目约束。

## 运行分层

### 1. App Mode 层

- `OpenComputerUse` 默认 app 模式会拉起 `PermissionOnboardingApp`。
- app bundle 以 `LSUIElement` agent-style 形态运行，默认不在 Dock 暴露常驻图标，但仍可按需显示权限窗口。
- 当用户从终端执行 macOS 版 `open-computer-use mcp`、`doctor`、`call`、`snapshot` 或 `list-apps` 时，CLI 会先通过 LaunchServices 启动同一个 `.app` bundle 的隐藏 app agent，并通过用户临时目录下的 Unix domain socket 转发请求；真正调用 Accessibility、ScreenCaptureKit 和动作 tools 的进程始终是 `Cherry Computer Use.app`，不是 iTerm / Terminal / Node launcher。默认 Socket 使用 Cherry 独立名称，避免连接到上游 app；嵌入式宿主可设置 `OPEN_COMPUTER_USE_AGENT_SOCKET_NAMESPACE`，使其使用 namespace 摘要对应的私有 Socket，避免与其他 OCU bundle 共用 Agent。
- CLI 与 MCP proxy 会把调用进程中 `OPEN_COMPUTER_USE_*` 前缀的环境变量随请求转发给 app agent，并只在该请求执行期间临时覆盖 agent 环境；这让 `click_method=global` 的进程级安全门和 debug 开关在 app-agent 架构下仍按调用方配置生效。
- 主窗口负责渲染 `Accessibility` / `Screen & System Audio Recording` 两类权限卡片、`Allow` / `Done` 状态和 relaunch 后的状态收敛；当两项权限都已完成时会自动关闭，不再要求用户手动退出。
- 辅助 drag panel 会跳转到对应的 `System Settings` 页面；点击 `Allow` 后，panel 会从主窗口里的按钮位置做一段 spring + curved frame 的入场，再落到 `System Settings` 内容区下沿。panel 默认保持在窗口右侧内容区下方居中并固定贴近窗口底边，不再依赖实时扫描权限页内部 `+ / -` 控件行；窗口层级上会显式排在当前 `System Settings` 窗口之上，避免被权限列表内容盖住，同时尽量减少对系统设置自身滚动区域的干扰。panel 内也补了显式返回按钮，允许用户中断当前 guidance、回到 onboarding 主窗口重新选择权限步骤。
- SDK 复用同一套拖拽 UI，但保持请求存活至拖拽被接受、完成或关闭；成功 drop 立即收起浮层并结束 SDK 引导，取消 drop 保留面板。SDK 仅返回 runtime preflight 状态，不从拖拽结果推断授权；窗口不会自行退出/重启协议进程，宿主在结束后关闭会话并用新 helper 复查。
- 旧 CLI/app 模式的权限状态会合并 TCC 持久授权记录与当前 app 进程的 runtime preflight：TCC 中任一匹配 client 已授权即可视为 granted，避免 CLI 子进程与 GUI app 对授权状态看到不一致的结果；如果当前 `.app` 进程已经通过 `AXIsProcessTrusted()` / `CGPreflightScreenCaptureAccess()`，也会立即视为 granted，避免 stale 或不匹配的 TCC path 记录让 onboarding 浮层继续停留。正式 release 仍以 CI 打出来的 `Cherry Computer Use.app` 为准，而本地 debug/dev 打包现在显式命名为 `Cherry Computer Use (Dev).app`，并在 dev bundle 运行时优先认当前 dev 副本，避免系统设置里出现两个完全同名的条目。

### 2. MCP 层

- 面向 MCP host 的外部 transport 仍是 `stdio`；macOS 终端 CLI 到 `.app` app agent 之间额外有一层本地 Unix domain socket 代理，用来保证真实 automation 运行在 app bundle 权限身份下。
- 当 `OPEN_COMPUTER_USE_VISUAL_CURSOR` 未被显式关闭时，`mcp` 命令会切到一个最小 AppKit runtime：主线程保留 event loop 承载 overlay UI，stdio server 仍在后台线程串行读取与响应。
- 请求 framing 采用一行一个 JSON-RPC message。stdio、app-agent 和 proxy 按请求设置 autorelease pool，避免截图和响应对象一直累积到连接断开。CLI 代理前按调用方工作目录解析 `--args-file` / `--calls-file`。
- 当前支持的 method：
  - `initialize`
  - `notifications/initialized`
  - `notifications/turn-ended`
  - `ping`
  - `tools/list`
  - `tools/call`
- `notifications/turn-ended` 是开源版显式的 turn boundary hook；收到后会清理当前进程里的 visual cursor overlay。CLI `open-computer-use turn-ended [payload]` 也会通过 macOS distributed notification 通知正在运行的 AppKit MCP 进程执行同一类清理，用于接 Codex legacy notify 的 after-agent payload。

### 3. Tool Service 层

- `ComputerUseService` 负责把 Computer Use tool 请求映射到本地能力，`ComputerUseToolDispatcher` 则把 11 个 tool 的参数解析与 service 方法分发收敛成 MCP server 和 `open-computer-use call` 共用的一层。
- `list_apps` 通过 Spotlight metadata query 拉取标准 application 目录里的 app bundle，并读取 `kMDItemUseCount` / `kMDItemLastUsedDate_Ranking` 这类系统元数据；再与 `NSWorkspace` 的运行态 app 合并，输出“当前运行中 + 近 14 天用过”的视图。
- `get_app_state` 分别按 `include_ax` / `include_screenshot` 采集控件树与截图，至少选择一个通道。macOS 支持明确窗口、focused sheet、被遮挡及其他 Space 的窗口，窗口身份与截图必须对应；CLI 的激活恢复和 SDK 默认不激活约束分别保留。节点预算优先可见操作控件，结果恢复文档顺序。fixture 仍仅走测试 bridge；详细契约见[新增桌面能力](design-docs/upstream-desktop-capabilities.md)。
- MCP `tools/list` 在原有 9 个 tools 上增加 macOS `query` / `select_text`；三端支持按需观察，平台专属选项拒绝静默降级。
- `open-computer-use call <tool> --args '{...}'` 会直接输出 MCP-style JSON result；`open-computer-use call --calls '[...]'` / `--calls-file <path>` 会在同一进程里顺序执行 JSON 数组里的 tool calls，并复用同一个 `ComputerUseService` 内存态，因此 `get_app_state` 之后的 action tool 可以继续使用同一轮 snapshot 的 `element_index`。序列执行默认会在成功的相邻操作之间 sleep 1 秒，也可以用 `--sleep <seconds>` 覆盖；遇到 `isError=true` 的 tool result 后停止。
- 对真实 app 的 `get_app_state` / action tool 入口，当前只保留一层密码管理器 bundle denylist：bundle-id 直传时直接返回 safety denial；名称匹配时默认不解析到这些 app。终端、Chrome / Atlas 和系统组件不再属于内置阻止目标。
- 普通 app 的 element frame 当前按“窗口左上角为原点”的 window-relative 坐标输出，便于后续把 `element_index` 和截图坐标统一到同一套参考系。
- `click` / `set_value` 在执行真实动作前后，会额外驱动一层透明 `SoftwareCursorOverlay` window：两者的移动阶段现在共用一条 heading-driven 的官方风格 motion 内核，显式把“当前 cursor 朝向”和“最终 resting pose”一起喂给选路器，优先生成需要时先掉头、再沿车头方向推进的 C 形/单侧大弧轨迹；首次显示时按官方 binary 的 fresh state 从 AppKit 全局 `(0,0)` window origin 生成起点，后续动作继续复用上一帧 visible tip。真正显示出来的 cursor 不再直接等于 path sample，而是经过一层独立的 visual dynamics 状态，把 visible tip、velocity、angle 和 fog/offset 持续推进。`click` 结尾会衔接 click pulse 和更明显但仍然很小的 rotate wobble，`set_value` 则只做 settle / idle，不给 pulse；两者收尾后会在目标点继续保持 idle 状态，等待下一次动作时 tip 保持 anchored、只保留可感知的小角度摆动；只有连续 30 秒没有新动作时才做 cleanup，这样连续 tool call 不会反复从 fresh `(0,0)` 起步；如果宿主在任务 / turn 结束时发出 `turn-ended`，cursor 会立即消失并清掉本轮位置状态。
- overlay 的 visual style 不再自己从官方 app bundle 裁 `SoftwareCursor` 小图；主 MCP runtime 现在和 `CursorMotion` 一样优先渲染仓库里沉淀的 `official-software-cursor-window-252.png` baseline，只有资源缺失时才退回 `OpenComputerUseKit` 内部的程序化 pointer/fog fallback。命中点 anchor 仍固定在 `126x126` 画布里的同一组 tip-offset 上；glyph 自身的 neutral heading 继续沿用 `CursorMotion` / 官方 baseline 的 `-3π/4`。主 runtime overlay window 按 AppKit 全局坐标移动，因此在把 AX / `CGWindowList` 产出的 y-down screen-space 点击目标喂给 overlay 之前，会先转换成对应屏幕的 AppKit 全局坐标；路径选路用屏幕上实际可见的 AppKit forward heading，进入 visual dynamics / render state 前则把 velocity 的 y 轴翻回 CursorMotion 的 y-down screen state，再交给 AppKit 绘制层做角度和 `dy` 翻转。程序化 fallback 保留 neutral artwork correction，把它的天然轮廓轴对齐到 `CursorMotion` / 官方 baseline 的 `-3π/4` forward 方向，但不让实验线依赖 runtime 代码。
- overlay 的层级不再固定 `.floating`；现在会跟随 snapshot 命中的目标 window id / layer，把自己排到该目标 window 之上，而不是粗暴压到所有前台 app 最上层。
- overlay 的曲线路径不再只按固定 Bezier 模板生成；当前主线采用 reverse-engineering 约束下的 heading-driven candidate 族，候选只保留 `direct` / `turn` / `brake` / `orbit` 这些能稳定产出单侧主弧的 family，并继续保留 target-window 命中策略作为同类候选间的 tie-break。原始 binary lift 恢复出来的 `20` 条路径和 score 仍然保留在独立的 `StandaloneCursor` viewer / Python 重建脚本里，用于对照分析，不再直接作为 runtime 默认 chooser。
- overlay 的 progress 曲线也不再是固定 `easeInOut`；主线现在复用官方 `response=1.4`、`dampingFraction=0.9`、`dt=1/240` 的 spring/`VelocityVerlet` 形状，默认 move 时长对齐已恢复出的 close-enough endpoint-lock 时间 `343 / 240 = 1.4291667s`，不再按路径距离额外压缩。
- overlay 不再依赖临时 `terminal settle` 补丁来修尾；主线现在统一改成“路径层给目标点，visual dynamics 层给可见姿态”的双层模型，所以 move 末段、pulse 和 idle 共用同一套状态，不会再出现 endpoint 锁住后只剩原地翻角的收尾。
- overlay 的渲染输入也从单一 `rotation` 扩展成 `rotation + cursorBodyOffset + fogOffset + fogScale`，让速度滞后能真正体现在画面上，而不是只存在于主循环内部状态；其中 `rotation` 现在按二进制里 `SoftwareCursorStyle.angle + CursorView._animatedAngleOffsetDegrees` 的分层去近似，不再把“跟随运动方向的主朝向”和“小幅 wiggle offset”压成同一个受限小角度。
- 动作型 tools 对普通 app 采用“非侵入优先，物理指针路径显式 opt-in”策略：
  - `perform_secondary_action` 只执行目标元素已经暴露出来的 AX action；Safari 这类 AppKit custom action descriptor（例如 `Name:close tab ...`）会显示为短名称并准确映射回过滤后的原始 AX action，避免 raw/rendered action 错配；短名称与其他显示名称或任一其他原始 AX action（包括被过滤的动作，忽略大小写）冲突时保留完整 descriptor，保证输出 selector 不被原始动作精确匹配抢占；无效或歧义 action 返回官方风格的 `... is not a valid secondary action for ...`，fixture 的 `Raise` 路径也不再为了测试去准备全局物理指针输入
  - `set_value` 会先用 `AXUIElementIsAttributeSettable(kAXValueAttribute)` 判断目标是否真的是可设置值元素，只有 settable 时才调用 `AXUIElementSetAttributeValue`；不可设置时返回官方风格的 non-settable 错误，写入后直接读回 AXValue 最多 0.6 秒，按真实类型核对，未确认则返回可能已写入的错误；不退到键盘输入、剪贴板或未公开的文本替换接口
  - `click.click_method` 是开源版的可选扩展，支持 `auto`（默认）、`accessibility`、`app_post`、`sky_click` 和 `global`。未传参数时继续使用原有自动路由；显式模式不会静默 fallback 到其他实现。`accessibility` 只接受 `element_index`；其余 mouse 路径可以使用 `element_index` 的计算落点或原始 `x/y` 坐标。
  - element-targeted `click` 的 `auto` 左键路径会先试原生列表的 `AXSelectedChildren` 选择，再试 `AXPress` / `AXConfirm` / `AXOpen` 这类真正语义化的激活动作；如果目标本身不可点，还会继续尝试与目标 frame 相交的子孙 AX 元素；坐标点击的后代候选必须包含原点击点，窗口索引不扫描内部按钮。后代搜索可覆盖 Finder sidebar row 下面暴露 `AXOpen` 的 cell，并继续尝试命中点附近的 AX hit-test 结果，最后进入现有 non-AX 分支：未开启全局指针环境变量时使用 `postToPid` 定向鼠标事件，开启时直接使用全局 HID 事件。`AXRaise` / `kAXMainAttribute` / `kAXFocusedAttribute` 这类 activation-only fallback 只允许窗口级元素使用，避免普通静态文本或容器把“获得焦点”误报成“点击已处理”；`click_count > 1` 也会优先重复可用的 AX action。
  - 显式 `click_method=accessibility` 只执行上述 AX 语义动作；显式 `click_method=app_post` 绕过 AX 候选和后代扫描，直接通过 `CGEvent.postToPid` 向目标进程发送 `mouseMoved` / down / up；显式 `click_method=sky_click` 只在 macOS 接受左键单击/双击，它验证当前 snapshot 的 `CGWindowID` 仍为同一 PID 所有且 on-screen，仅通过 `SLPSPostEventRecordTo` 让目标应用短暂进入 synthetic-active 状态，绝不向真实前台应用发送 defocus record，再按 Chromium-compatible recipe 发送 target move、`(-1,-1)` primer 和真实 down/up。每个鼠标事件同时经动态解析的 `SLEventPostToPid` 与公开 `postToPid` 投递，并带 window-local location、PID/window 和 click-group 字段；renderer settle 后只撤销目标的 synthetic-active 状态。`sky_click` 的 action-result snapshot 刷新也禁止 activate / `AXRaise` 恢复，目标状态瞬时不可读时直接失败。它不改变 `auto`，任一步失败也不 fallback。显式 `click_method=global` 同样绕过 AX，但通过 `.cghidEventTap` 发送系统级指针事件。`global` 还必须设置 `OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1`，否则在移动 visual cursor 或发送输入前拒绝请求。
  - 对 renderer 合成的 summary `text` 行，`click` 不再默认点击父容器中心；这类元素使用左侧安全锚点。对普通 row/container/text 的后代候选，也会过滤右侧紧凑 hover action（例如 Lark / Electron 会话列表里的“完成”勾），避免把主行点击误操作成 side action；Electron/Lark 这类 app 的 WebArea 合成文本会优先寻找紧邻的行级 `AXPress` 祖先并静默执行，避免用物理鼠标点行。浏览器 WebArea（例如 Chrome/GitHub）不走这条 Electron-scoped 行级祖先点击优化，仍保留通用 link/container 点击路径。命中点如果只反查到覆盖整页的 Electron/WebArea 级 AX 元素，不再继续扫描整个大容器的子孙候选，避免一次行点击被远处的可点击元素截走。
  - `AXUIElementCopyElementAtPosition` 做坐标命中，尽量把 coordinate click 反解成可操作 AX 元素
  - `CGEvent.postToPid` 定向发送键盘事件，避免为了 `type_text` / `press_key` 抢前台；`type_text` 会把文本按 Unicode extended grapheme cluster 聚合成小批量 `keyboardSetUnicodeString` 事件，避免中文标点、emoji / 代理对和组合字符被逐个 UTF-16 code unit 拆开后在 Electron 富文本输入框里乱序或变形。CLI/MCP 的 `type_text` 在执行时读取当前 AX 焦点，优先写 `AXSelectedText`，否则在可读写选区的控件中按 UTF-16 范围替换 `AXValue` 并恢复插入点；保持 Unicode 与字面空白，写入失败不通过键盘重复发送。只有尚未写入且当前焦点仍是同一可编辑元素时才允许定向键盘回退。SDK 的 CDP/原生键盘输入路径保持独立；`press_key` 的 xdotool parser 覆盖官方 binary key table 里常见的 `BackSpace`、`Page_Up`、`Prior` / `Next`、`F1...F12` 和 `KP_*` alias
  - `scroll.pages` 对齐官方 `1.0.755` 的 `number` schema，支持小数页数；整数页且目标暴露 `AXScroll*ByPage` 时优先走 AX action，否则用 `CGEvent.postToPid` 向目标进程定向发送 scroll event
  - `drag` 仍是 coordinate-only API，但默认不再使用全局 `.cghidEventTap` mouse event；默认改为 `CGEvent.postToPid` 定向发送 mouse move / down / dragged / up 事件，避免移动用户真实硬件光标；这些 coordinate tool 的 `x/y` 先按 screenshot pixel 坐标解释，再依据截图像素尺寸与目标 window bounds 的比例映射回 window point / Quartz global 坐标，避免 Retina 窗口上把 2x 像素误当成 1x point 导致点击落到错误位置
  - `click` / `scroll` / `drag` 在环境变量未开启的默认配置下不会走全局 `.cghidEventTap`，因此不会移动或抢占用户真实鼠标；`OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1` 是全局指针能力的进程级安全门，显式 `click_method=global` 仍必须通过这层授权。默认路径不再为了 fallback 调用 `NSRunningApplication.activate`。`drag` 的结果会在 snapshot 文本之后、截图之前附带一条 `Drag delivered via ...` 文本项，说明本次走的是 `app_post` 定向投递还是全局指针路径；默认路径下同时说明 `postToPid` 事件不经过 window server，因此无法驱动窗口移动、文本拖选、Finder 拖放这类 window server 拖拽会话。`drag` 的 tool description 也同步说明了这一限制和对应环境变量。显式开启全局路径后，拖拽使用默认 event source 向 HID tap 投递，按距离插值并为每步写入位移 delta；macOS 26+ 的 down / dragged / up 还会共享一个手势事件编号，使 window server 能识别窗口移动、文本拖选和 Finder 拖放所需的真实拖拽会话

### 4. Fixture Bridge

- `OpenComputerUseFixture` 会把自己的窗口与元素状态写到临时 JSON 文件。
- 对 fixture 的 `get_app_state` 和少量测试专用动作，会通过 `FixtureBridge` 走显式 command 通道。
- 这个 bridge 只服务于仓库内 deterministic smoke path，不是面向真实第三方 app 的能力边界。
- 因为 SwiftPM 裸 executable 形式启动的 fixture 没有稳定的 bundle identifier，`list_apps` 会仅对 `OpenComputerUseFixture` 注入一个内部 synthetic identifier，保证 smoke suite 仍能覆盖 `list_apps`，普通第三方 app 仍按真实 bundle id 输出。

### 5. Cursor Lab

- `StandaloneCursor` 是一个新的独立 SwiftUI/AppKit demo target，可通过 `swift run StandaloneCursor` 本地启动。
- 这条线优先验证 Python 重建脚本已经收敛出来的核心：`20` 条候选路径、`measure + score`、`prefer in-bounds then lowest-score` 选路，以及 `response=1.4` / `dampingFraction=0.9` / `dt=1/240` 的 raw spring timeline。
- 当前它刻意不引入 speculative 的 wall-clock duration 映射，也不复用 `CursorMotion` 里更偏视觉手感试验的 pose dynamics。
- `CursorMotion` 是一个单独的 SwiftUI demo target，可通过 `swift run CursorMotion` 本地启动。
- 这条线优先验证 motion model 本身：当前主线是 heading-driven 的 turn / brake / orbit / direct candidate 族、spring progress、独立 visual dynamics 和 debug UI；moving 阶段真正画出来的箭头角度会持续跟随 visual dynamics 的主 heading，接近停住后再平滑回到默认 resting pose，并在 idle 阶段保留原地小摆角。
- lab 的 cursor 视觉继续以 `scripts/render-synthesized-software-cursor.swift` 为参考：优先使用仓库里保存的官方 `252x252` runtime baseline 图，缺失时再退回脚本里的 procedural pointer/fog 近似；settle 态也改成中心固定的小幅摆角，而不是继续沿 XY 轻微漂移。
- 当前它不接真实 tool call，也不回写主 `SoftwareCursorOverlay`，目的是把实验噪音与产品行为边界隔离开。

### 6. Windows Runtime

- Windows runtime 位于 `apps/OpenComputerUseWindows`，以 Go 维护 CLI、`call --calls` sequence、MCP JSON-RPC、tool schema 和进程内 snapshot cache。
- 构建入口是 `scripts/build-open-computer-use-windows.sh --arch arm64|amd64`，默认输出到 `dist/windows/<arch>/open-computer-use.exe`；npm release package 会把两个 Windows artifact 内置到已有 root/alias packages，Node launcher 按 `process.platform/process.arch` 自动选择。
- Go runtime 通过 `go:embed` 带上 `runtime.ps1`，执行 tool call 时临时落盘并调用 Windows PowerShell。PowerShell bridge 使用 `System.Windows.Automation` 做 app/window/element discovery、tree rendering、UIA pattern action、ValuePattern set value 和 ScrollPattern scroll；当目标 app 不暴露对应 pattern 时，fallback 到 `PostMessage` / `SendMessage` 形式的 Win32 window message。
- 输入按“真实输入窗口”投递，而不是按进程主窗口：`ApplicationFrameHost` 只承载 UWP 的框架窗口（`ApplicationFrameWindow`），输入队列在子窗口 `Windows.UI.Core.CoreWindow`；Chromium/Electron 的输入在 `Chrome_RenderWidgetHostHWND`。`Get-InputWindowHandle` 负责这层解析，`type_text` 的字符路径因此也能用于计算器这类没有文本控件的应用。经典 Win32 窗口保持原有的 posted 消息路径（顶层窗口）。宿主内容的坐标点击优先用真实指针（前台 `SendInput`），后台则在目标自己的树里做遮挡无关的命中测试并触发元素 pattern（`Send-SemanticClick`）；无法投递的按键与指针语义返回 `UNSUPPORTED_CAPABILITY`，不再返回成功却无效果。
- 窗口身份是 HWND，而不是 `Process.MainWindowHandle`：共享宿主（`ApplicationFrameHost`）的一个 PID 下挂着多个应用的窗口，`MainWindowHandle` 只返回其中一个且会随激活跳变。bridge 用 `EnumWindows` 枚举真实顶层窗口，UWP 按每个窗口的宿主 AUMID 匹配目标；校验用 `IsWindow(hwnd)` + `GetWindowThreadProcessId(hwnd) == pid`，`apps` 也按窗口枚举，因此计算器与设置是两个独立的 app。 SDK 发现目标时跳过任一边长不超过 1 像素的窗口。普通应用优先使用仍在可见候选列表中的主窗口，否则选同进程的首个有效候选。Windows SDK 的 `listWindows` 与 `getAppState({ windowId })` 复用同一候选规则，窗口 ID 限于应用会话，动作回读沿用快照窗口。多个合格窗口并存时，键盘通过原生窗口路由，避免按网页标题猜测 CDP 目标。
- Windows CLI/MCP 截图与 SDK 一样使用目标 HWND 的 PrintWindow；CLI 在采集前后核对窗口几何并拒绝无效、隐藏或最小化窗口，不再截取可能属于遮挡应用的桌面像素。macOS/Windows 的 `set_value` 写入一次后直接读回最多 0.6 秒，未确认则报错；Windows/Linux CLI 的 `set_value` 保留原始空白和空字符串。
- Windows runtime 默认只连接已经运行的 app，不会在 `get_app_state` 找不到进程时自动 `Start-Process`，也不会默认允许 `SetFocus` secondary action；这两条前台抢占路径分别需要 `OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH=1` 和 `OPEN_COMPUTER_USE_WINDOWS_ALLOW_FOCUS_ACTIONS=1` 显式打开。`type_text` 默认优先对可写文本控件的 child HWND 发送 `EM_SETSEL` / `EM_REPLACESEL`，不再默认走可能触发前台激活的 UIA `ValuePattern.SetValue` fallback；需要旧行为时必须设置 `OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK=1`。UIA pattern 和 Win32 message fallback 本身仍是 best-effort：很多控件可以在后台响应，但 Windows 没有一套对所有 GUI toolkit 都等价于 macOS AX 的后台键鼠输入模型。
- 这 9 个 tool 的协议面与 macOS 主线保持一致：`list_apps`、`get_app_state`、`click`、`perform_secondary_action`、`scroll`、`drag`、`type_text`、`press_key`、`set_value`。其中 element-targeted action 会优先复用上一轮 `get_app_state` 的 runtime id / automation metadata，coordinate action 使用 screenshot/window-relative 坐标。
- Windows `click_method=accessibility` 映射到 UI Automation pattern，`app_post` 映射到 HWND `PostMessage`；macOS-only 的 `sky_click` 和没有实现的 `global` 都会在 snapshot lookup 前明确返回 unsupported。`auto` 仍保持 UIA 优先、window message fallback 的现有行为。
- Windows UI Automation 需要运行在已登录用户的桌面 session 里。通过 SSH 作为脱离桌面的后台进程运行时，PowerShell 可以启动并返回 JSON，但系统可能不给它暴露顶层窗口；这种情况下 `list_apps` 会是空，`get_app_state` 可能返回 `appNotFound(...)`。
- 当前 Windows 侧仍是功能性第一版：没有 visual cursor overlay、没有 installer/onboarding、没有 code signing，也没有独立的 Windows smoke fixture。后续 TODO 记录在 `docs/exec-plans/active/20260422-windows-computer-use-runtime.md`。

### 7. Linux Runtime

- Linux runtime 位于 `apps/OpenComputerUseLinux`，以 Go 维护 CLI、`call --calls` sequence、MCP JSON-RPC、tool schema 和进程内 snapshot cache。
- 构建入口是 `scripts/build-open-computer-use-linux.sh --arch arm64|amd64`，默认输出到 `dist/linux/<arch>/open-computer-use`，并在同目录构建 Wayland 辅助进程 `open-computer-use-wayland`（发布构建用 `--portable-helper`：cargo-zigbuild 按 glibc 2.28 链接，可在一台机器上交叉构建两个架构；第三方声明由 `scripts/wayland-helper-notices.mjs` 生成）；SDK 平台包把两者放在 `runtime/` 下；npm release package 会把两个 Linux artifact 内置到已有 root/alias packages，Node launcher 按 `process.platform/process.arch` 自动选择。
- 显示后端按 [Linux 显示后端架构](design-docs/linux-display-backends.md) 分层：`internal/display` 定义共享类型与 provider 接口，`internal/display/x11` 实现 X11 截图、XTEST 与 guard，`internal/display/wayland` 是 Rust 辅助进程 `wayland-helper/`（`open-computer-use-wayland`）的客户端；辅助进程只在 Wayland 会话中按需启动：握手与只读探测、wlroots 合成器（Sway、Hyprland）上的虚拟键盘与虚拟指针、经合成器 IPC 的窗口定位与按窗口截图（W2，无对话框，按 IPC 报告的焦点窗口绑定目标）、GNOME 上经自有 Shell 扩展 `computer-use@cherryai` 的窗口定位、按窗口截图与虚拟输入（W4，用户以 `install-gnome-extension` 安装、重新登录并在 Shell 内授权），KDE Plasma 6 上经 KWin 脚本、`ScreenShot2` 与 `fake_input` 的同类能力（W5，用户以 `install-kde-integration` 写入授权，无需重新登录），以及其他情况下通过门户 RemoteDesktop + libei 的键盘输入（W3）；`doctor` 输出会话报告。Wayland 下按键前用 AT-SPI 确认目标窗口为 ACTIVE；SDK 通过 `remoteDesktop` 权限获得授权，CLI 首次使用时弹出系统对话框。测试只在 `testdata/x11-session.sh`、`testdata/gnome-session.sh` 与 `testdata/wlroots-session.sh` 的隔离会话中发送全局输入，三者使用私有的 XDG 目录。
- `internal/desktop` 是 SDK 与 CLI/MCP 共用的原生引擎：直接通过 D-Bus 读取 AT-SPI2 的应用、窗口、深度优先树、Action/Text/EditableText/Value，按 PID 与标题在 X11 截取唯一窗口。引擎持有原生引用和执行前重新校验，不持有协议 ID 或快照缓存；每个 runtime 各有一个实例和连接。SDK 适配见 `sdk.go`，CLI/MCP 适配见 `cli_engine.go`，后者保持原有文本树格式、`runtimeId` 路径与元素索引。
- 语义动作只派发一次、不重试，也不在失败后改用指针：`click` 选择 click/press/activate 等动作；次级动作按名称或描述匹配，重名即拒绝；`set_value` 对 Value 做数值与范围校验，对 EditableText 要求可编辑，并读回结果；`type_text` 只写入窗口中唯一获得焦点的可编辑文本，替换选区或插入光标处，Unicode 以字符偏移、UTF-8 字节长度提交并读回确认。
- Linux 上最接近 macOS AX 的是 AT-SPI2/D-Bus accessibility，而不是一套统一的后台键鼠输入模型。坐标/非左键/多击 `click`、`drag`、`press_key`、`scroll`（翻页键），以及找不到焦点文本框时的 `type_text`，经 X11 XTEST 发送全局输入：键盘要求目标 X 窗口持有焦点，指针要求落点下方正是目标窗口，否则在发送前拒绝；键位按当前映射查找，缺少的字符临时映射到空闲 keycode 后恢复。X server 不会在 XTEST 客户端断开时释放按键，所以每个 runtime 启动私有的 `input-guard` 子进程，按下前先登记；runtime 以任何方式退出时 guard 读到 EOF，只释放该 runtime 仍按住的键、按钮和临时映射。SDK 需要 `allowGlobalInput: true`，Wayland 下报告 unsupported；CLI 沿用原有门控（仅 `click_method=global` 需要环境变量），在 Wayland 中只能到达 XWayland 窗口，原生 Wayland 窗口会被拒绝而不是假装成功。
- Linux runtime 需要运行在已登录桌面用户 session 里。缺少 `XDG_RUNTIME_DIR`、`DBUS_SESSION_BUS_ADDRESS` 或 display 环境时，CLI 会从 `/run/user/<uid>` 和常见桌面进程自动发现当前用户的 session bus、display / Wayland 值并显式传给引擎；SDK 使用自身进程环境，不修改它。纯 SSH tty 如果找不到已登录桌面 session，可以启动二进制，但不能直接 inspect 或操作 GUI session。
- `get_app_state` 的 accessibility tree 在 GTK/GNOME app 上可能很深，Linux 使用与 macOS / Windows 一致的 1200 节点、64 层默认 tree budget，并支持显式提高 `max_tree_nodes` / `max_tree_depth`。截图在 X11 中按窗口截取，Wayland 下在 Sway（窗口区域，有浮动窗口重叠时拒绝）、Hyprland（toplevel export）、启用扩展的 GNOME（窗口自身绘制，被遮挡也可截取）与安装集成的 KDE（KWin ScreenShot2）中按窗口截取；其他情况省略 image block，不截取桌面区域。
- 这 9 个 tool 的协议面与 macOS / Windows 保持一致：`list_apps`、`get_app_state`、`click`、`perform_secondary_action`、`scroll`、`drag`、`type_text`、`press_key`、`set_value`。其中 element-targeted action 会优先复用上一轮 `get_app_state` 的 runtime path metadata，coordinate action 使用 screenshot/window-relative 坐标。
- Linux `click_method=accessibility` 映射到 AT-SPI action，`global` 映射到 AT-SPI mouse synthesis 并要求全局指针环境变量；AT-SPI 没有等价的进程定向 mouse dispatch，因此 `app_post` 和 macOS-only 的 `sky_click` 会在 snapshot lookup 前明确返回 unsupported。`auto` 仍保持 AT-SPI action 优先、mouse synthesis fallback 的现有行为。
- 当前 Linux 侧仍是功能性第一版：没有 visual cursor overlay、没有 installer/desktop entry；`testdata/gtk_fixture.py` 与 `testdata/x11-session.sh`（嵌套 Xephyr 或 Xvfb 的隔离 X11/D-Bus/AT-SPI 会话）只供测试使用，全局输入测试只在隔离会话中运行。共用引擎的后续阶段见 `docs/exec-plans/active/20261009-linux-shared-engine.md`。后续 TODO 记录在 `docs/exec-plans/active/20260422-linux-computer-use-runtime.md`。

## 关键边界

- 普通 CLI/MCP 仍提供本地接口；可选 Locked Use 系统组件独立校验 Cherry 签名、调用方与租约，使用特权 Broker、Guardian 和认证插件。SDK 必须显式启用任务保护，普通调用不安装组件；尚不具备宿主产品完整的 session approval 界面。
- 因为官方 `SkyComputerUseClient` 带有宿主侧 launch constraints，普通 stdio MCP client 在本机上可能被系统直接杀掉；如果要探测官方 bundled `computer-use`，`scripts/computer-use-cli` 的 app-server 模式现在只适合做工具清单和协议面观察。官方 `1.0.755` 的真实 tool call 还会经过 service-side sender authorization / active IPC client 追踪，外部 raw helper 即使走已签名 Codex binary，也可能返回 `Sender process is not authenticated`；需要真实使用官方工具时应走正常 Codex agent/tool 调用链，开源版则继续提供可直连的 `open-computer-use` MCP server。
- 当前权限引导已经具备可运行 app、深链、拖拽辅助，以及一版更接近官方的 accessory panel 入场动画和返回 affordance；点击链路也已经补上独立 visual cursor、官方 asset fallback 和相对目标 window 的排序逻辑，并且在 overlay 可见期间会持续重申“排在目标 window 之上”，避免用户手动激活目标 app 后 cursor 被目标窗口重新盖住；但整体还没有完全复刻官方那套嵌入式 choreography / host 集成 / session approval 体验。
- macOS screenshot 通过 `ScreenCaptureKit` 捕获已校验归属的目标窗口，支持 PNG/JPEG/无损 WebP、尺寸与 JPEG 质量；返回实际 MIME，不落盘。CLI 读取 Cherry 独立配置，SDK 使用调用参数。截图超时返回不可用；输入按实际图像像素与 CG window bounds 映射，拒绝无效几何和不匹配窗口。Windows/Linux 保留 PNG。
- 会话状态现在是进程内内存态，保存每个 app 最近一次 snapshot 和 element index 映射。

## 主要验证路径

- 单元测试：`swift test`
- 独立 AppKit 输入回归：`OPEN_COMPUTER_USE_RUN_UPSTREAM_LIVE_TESTS=1 OPEN_COMPUTER_USE_VISUAL_CURSOR=0 swift test --filter UpstreamNativeInputTests`（需辅助功能权限，不需要录屏权限；只操作测试进程的窗口）。
- 在上述命令上增加 `OPEN_COMPUTER_USE_RUN_AGENT_DISPLAY_LIVE_TEST=1`，显式验证 fixture 虚拟屏停放、既有显示器原点与窗口恢复；只需 AX 权限，会临时创建虚拟屏。
- standalone cursor 构建：`swift build --product StandaloneCursor`
- cursor lab 构建：`swift build --product CursorMotion`
- 端到端 smoke：`./scripts/run-tool-smoke-tests.sh`（11-tool 注册、原有工具与 `select_text` 的 headless fixture 回归、visual cursor idle；真实 AX query 另有定向测试）。
- app 打包：`./scripts/build-open-computer-use-app.sh debug`
- 权限 onboarding 端到端回归：`./scripts/run-permission-onboarding-e2e.sh`（需要当前 macOS 对被测 `open-computer-use` 已授予 Accessibility 与 Screen Recording；默认禁用 app-agent proxy 来测试当前 CLI 运行态，可用 `OPEN_COMPUTER_USE_E2E_CLI=/path/to/open-computer-use` 指定被测 CLI，或用 `OPEN_COMPUTER_USE_E2E_DISABLE_APP_AGENT_PROXY=0` 显式覆盖默认代理行为）
- npm staging：`node ./scripts/npm/build-packages.mjs`
- release tgz：`./scripts/release-package.sh`
- skill 打包：`npm run package:skill`
- Windows runtime 单测：`(cd apps/OpenComputerUseWindows && go test ./...)`
- Windows exe 构建：`./scripts/build-open-computer-use-windows.sh --arch arm64`
- Linux runtime 单测：`(cd apps/OpenComputerUseLinux && go test ./...)`
- Linux binary 构建：`./scripts/build-open-computer-use-linux.sh --arch arm64`
- 对比样本：`artifacts/tool-comparisons/20260417-focus-behavior/`
- 手工诊断：
  - `open-computer-use doctor`
  - `open-computer-use snapshot <app>`
  - `open-computer-use call list_apps`
  - `open-computer-use call --calls '[{"tool":"get_app_state","args":{"app":"TextEdit"}}]'`

## 上游同步边界

当前已按用户确认接入上游桌面能力，保留 Cherry 的 SDK、Linux/CDP 和发布体系；不是整仓 upstream merge。来源与实现边界见[新增桌面能力](design-docs/upstream-desktop-capabilities.md)，此前判断保留在[上游同步评估](references/upstream-reconciliation-20261109.md)与[能力复评](references/upstream-feature-adoption-20261113.md)。
