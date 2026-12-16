# 功能发布记录

## 2026-12

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-12-16（未发布） | 桌面操作与 SDK 迁移 | 减少误操作，改善窗口选择和取消体验。升级前请删除 `taskOptions.virtualDisplay` 和 `windowPlacement`。 | 移除 macOS 虚拟屏和窗口停放，保留 Locked Use 并改进异常恢复。Windows CLI/MCP 支持列窗和识别弹窗，拒绝向无响应或更高权限窗口输入。Linux 拒绝越界点击及离屏文本输入。三端统一 MCP 取消处理。 |
| 2026-12-15（未发布） | SDK 桌面任务 | 在指定窗口按控件定位，验证操作结果，减少其他客户端干扰。 | 支持有界查询、增量观察、条件写入和派发回执。macOS、Windows 与 Linux X11 可选择等待输入空隙。窗口级指针活动仅支持 macOS。 |
| 2026-12-11（未发布） | SDK 窗口选择 | macOS、Windows 与 Linux 均可列出应用窗口并按 ID 指定观察目标。 | Windows 默认选窗跳过 1×1 辅助窗。Linux 支持按 AT-SPI 身份选择同名窗，截图与全局输入仍需唯一匹配显示后端的窗口。 |

## 2026-11

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-11-14（未发布） | Windows SDK 启动 | 恢复因按需观察脚本语法错误而失败的 SDK worker 启动。 | 修复省略控件树响应的括号，补齐三个内嵌脚本解析及 SDK 采集模式回归；CI 同时覆盖 Windows PowerShell 和 pwsh。 |
| 2026-11-13（未发布） | 桌面输入读回与坐标 | 减少 Chromium 选区已生效却报失败，以及 Windows 多屏坐标错位、滚动方向错误和经典子控件漏点。 | macOS 对一次选区写入有时限等待读回；Windows 统一物理 DPI、修复滚轮屏幕坐标与方向、按目标窗口内实际子控件投递点击并复核几何，现有宿主应用指针路径按整个虚拟桌面归一化。Windows 混合 DPI 仍待实机验收。 |
| 2026-11-13（未发布） | 后台任务恢复 | 停止任务或任务进程异常退出后恢复窗口，避免留下虚拟屏；后台观察不会带出另一文档的选区。 | 独立恢复进程与显示器进程、明确窗口及保存弹窗绑定、观察失败回滚、提前登记取消、HID 启动/权限撤销保护；虚拟屏在外侧角落排列并确认移除。完整锁屏和 Karabiner 接管仍须单独验收。 |
| 2026-11-13（未发布） | 更少干扰的桌面操作 | Agent 可直接查找控件、精确选中文字，按需获取树或截图，并在 macOS 显式选择后台窗口、虚拟屏与锁屏保护。 | macOS 新增 query/select_text、PNG/JPEG/WebP 配置、后台键盘、可选虚拟屏和 Locked Use；SDK 保留应用会话归属及确认清理，三端优化控件预算和密码字段保护。Locked Use 签名安装、完整锁屏循环与多物理显示器仍须实机验收，默认关闭。 |
| 2026-11-10 | 客户端应用图标查询 | 客户端可按需显示应用图标，无需在工具结果中重复传输图标。 | SDK 新增独立只读 `getAppIcon({ identity })`，三端返回 64×64 PNG。Windows 支持开始菜单的 Shell 条目、未列出的打包应用和 Settings 等托管窗口。缺少 EXE 图标资源时可读取快捷方式或 Windows UI 资源。Linux 通过 GTK 3/GdkPixbuf 解析 desktop entry 的 PNG、SVG 与主题图标。缺失图标或图像库时返回 `unavailable`。 |
| 2026-11-09 | 上游可靠性修复 | 避免空白处点击误触其他按钮、输入到旧焦点或忽略选区，以及写值未生效却报告成功。 | 选择性移植 macOS 点击范围、CLI/MCP 实时焦点与选区输入、异常坐标保护、请求临时对象释放、相对调用文件路径；macOS/Windows 写值读回，Windows CLI 目标窗口截图、Windows/Linux CLI 字面空白保留。保持 Cherry SDK/CDP、Linux Go 后端及发布身份。 |
| 2026-11-09 | Chromium / Electron 页面输入（CDP，Windows / Linux / macOS） | Edge、Chrome 和 Electron 应用在启动时带过远程调试开关的情况下，Agent 可以直接把文字和按键投递进页面：`+ * =` 等符号、中文与 emoji 都能原样写入，且不需要把窗口切到前台。 | `packages/runtime-go/webcdp` 新增跨平台 CDP 通道：从命令行或 `DevToolsActivePort` 发现端点、按窗口标题选页面 target、`Input.insertText`（写后回读校验）与 `Input.dispatchKeyEvent`（命名键/修饰键）；WebSocket 用标准库实现，无新增依赖。Windows/Linux driver 与 macOS 的 Swift session 在 `typeText`/`pressKey` 上优先尝试，失败回退原路径；`OPEN_COMPUTER_USE_DISABLE_CDP=1` 可关闭。 |

## 2026-11

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-11-09 | Windows 宿主应用输入与窗口识别 | Windows 上的 UWP/WinUI（计算器、设置）与 Chromium/Electron 应用现在可以真正接收文字输入、按键与坐标点击；同一进程里的多个 UWP 窗口不再互相顶掉目标。 | Windows bridge 把输入投递到真实输入窗口（`Windows.UI.Core.CoreWindow` / `Chrome_RenderWidgetHostHWND`），字符统一走 `WM_CHAR`，需要修饰键的按键与指针操作在前台走 `SendInput`，后台无法投递时返回 `UNSUPPORTED_CAPABILITY`；窗口身份改为 HWND（`EnumWindows` + 宿主 AUMID），`apps` 按窗口枚举。 |

## 2026-09

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-09-10 | macOS 拖拽修复 | 显式开启全局指针路径后，窗口移动、文本拖选与 Finder 拖放可收到启动真实拖拽所需的事件；默认路径的限制也会明确呈现。 | 发布 `0.3.5`：补齐拖拽位移、手势事件编号与 HID 投递时序，增加投递路径说明；同步升级 Go MCP SDK 到 `v1.4.1`。 |
| 2026-09-08 | drag 投递路径可见性 | 在默认安全配置下调用 `drag` 做窗口移动、文本拖选或 Finder 拖放时，结果会明确说明事件只投递给目标进程、为何没有效果，以及需要设置哪个环境变量，不再表现为“成功但无效果”。 | `drag` 结果新增一条 `Drag delivered via app_post` / `Drag delivered via global pointer path` 文本项；tool description 补充默认路径限制与 `OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1` 说明；skill 文档新增 Drag Delivery 章节；默认行为与安全门本身不变。 |
| 2026-09-08 | macOS 应用定位与 secondary action | 按名称定位应用时减少误选后台 helper，执行 secondary action 时避免动作错配。 | 发布 `0.3.4`：优先匹配普通应用；支持 Safari custom action 短名称，并修复过滤后的动作映射和名称冲突。 |
| 2026-09-06 | macOS secondary action | Agent 可以通过 Safari 暴露的 `close tab` secondary action 可靠关闭标签页，不会因内部动作被过滤而误执行另一项动作。 | macOS renderer 将 `Name:close tab ...` 形式的 AppKit custom action descriptor 显示为短名称，executor 从同一组过滤后的 raw actions 做等价名称匹配，并拒绝歧义匹配；短名称与其他原始 action 冲突时保留完整 descriptor，避免误执行同名原始动作。 |
| 2026-09-06 | macOS 应用名称解析 | 按名称定位 Safari 等应用时优先匹配真实应用，避免同名后台 helper 抢占匹配结果。 | 按普通应用名称、普通应用 executable、后台应用名称、后台 executable 分级匹配；同级保持原顺序，bundle identifier 和安全过滤规则不变。 |
| 2026-09-01 | 内嵌 App Agent Socket 隔离 | 使用内嵌 OCU 的宿主不会再与用户全局 OCU 争用同一个 App Agent Socket，避免一个实例意外终止或替换另一个实例。 | 发布 `0.3.3`，为显式配置 namespace 的宿主生成确定性、短且不泄露原值的 Socket 文件名；未配置时继续兼容旧路径。 |

## 2026-08

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-08-29 | 跨平台文本与 Web 链接动作 | Linux 用户在 Ubuntu 24.04 等环境中可稳定使用文本操作；Chrome / BOSS 中的导航链接也能保持独立定位与点击。 | 发布 `0.3.2`，通过标准 AT-SPI 接口检测文本能力，并保留带 URL 的 Web 链接动作节点，避免父级通用动作吞掉链接语义。 |
| 2026-08-08 | Linux AT-SPI 文本能力检测 | Ubuntu 24.04 等 PyGObject 环境中的 `get_app_state`、`type_text` 和 `set_value` 不再因缺少非标准 `Accessible.is_text` / `is_editable_text` 属性而崩溃。 | Linux bridge 改为通过标准 `Accessible.get_interfaces()` 检测 `Text` / `EditableText`，并新增不依赖真实桌面的 Python 回归测试。 |

## 2026-07

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-07-30 | Web 可点击选项边界 | Chrome 等 Web 页面中的多个文本选项即使位于同一个摘要容器内，也能分别保留可操作的 `element_index`；BOSS 直聘转发弹窗中的“站内同事”“转发至其他”和“邮件转发”可以被独立定位。 | 发布 `0.3.1`，让带 `AXPress`、`AXConfirm` 或 `AXOpen` 的紧凑通用节点成为文本摘要边界并渲染为 `button`；普通纯文本压缩以及零尺寸、大面积通用节点过滤保持不变。 |
| 2026-07-27 | 可配置与后台点击 | 调用方可以显式选择点击实现，并在 macOS 上对被遮挡的同 Space 窗口执行后台点击，同时保持真实鼠标、前台应用、窗口焦点和层级不变。 | 发布 `0.3.0`，为 `click` 新增 `click_method`，提供 `auto`、`accessibility`、`app_post`、`global` 和 macOS-only `sky_click`；默认 `auto` 行为保持不变，显式模式失败时不静默切换实现，`global` 继续要求环境授权。 |
| 2026-07-20 | 匿名 Web 图标控件 | Chrome 等 Web 页面里的纯图标按钮即使没有可读名称，也能在 snapshot 中保留可点击的 `element_index`，Agent 可以更稳定地操作 icon-only 控件。 | 发布 `0.2.1`，保留具有 `AXPress` / `AXConfirm` / `AXOpen` 主动作且 frame 紧凑有效的匿名 `AXGroup` / `AXUnknown`，渲染为 `button`；同时继续过滤零尺寸节点和大面积通用点击容器。 |
| 2026-07-08 | 快照预算与长文本控制 | 长网页、长列表和复杂表格可以显式提高 accessibility tree 预算，读取长消息或文档时也能按需选择更大的文本上限或全文模式。 | 发布 `0.2.0`，三端默认 tree budget 统一为 1200/64，并为 `get_app_state` / `snapshot` 增加 `max_tree_nodes`、`max_tree_depth` 与 `text_limit` / `--text-limit`；`show_full_text` / `--show-full-text` 已由 `text_limit: "max"` / `--text-limit max` 替代。 |

## 2026-06

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-06-26 | npm CLI 短别名 | npm 全局安装后可以直接使用 `ocu` 作为 `open-computer-use` 的短命令，常用的 `ocu mcp`、`ocu call ...` 和 `ocu install-codex-mcp` 更适合日常输入。 | 发布 `0.1.54`，npm staging 包新增 `bin/ocu` 并复用现有 launcher；同步 README、skill 指引、CI/CD 说明和 release staging 检查，确保后续发版会验证短别名。 |
| 2026-06-11 | 快照长文本与 Windows 编码稳定性 | `snapshot` / `get_app_state` 默认文本截断在 macOS、Linux、Windows 上保持一致；需要读取完整长消息时可以显式打开 full-text 模式。Windows runtime 处理中文等非 ASCII tool 参数和 MCP 输出也更稳定。 | 发布 `0.1.53`，新增 `show_full_text` / `--show-full-text`，默认统一 500 字符并追加 `...`；修复 Windows operation JSON 读取和 PowerShell 输出编码；同时补 agent smoke 与 stress 验证脚本。 |
| 2026-06-03 | CLI element index 容错 | 手写 `open-computer-use call` JSON 时，`element_index` 写成数字也能正常点击、滚动或设置值，不再因为 JSON 数字类型被误认为缺少索引。 | 发布 `0.1.52`，macOS Swift dispatcher 与 Windows / Linux Go runtime 统一把整数型 `element_index` 规范化为字符串，同时继续拒绝空值和小数，并同步测试、skill 示例和 history。 |

## 2026-05

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-05-20 | macOS 权限完成态 | 已经完成 Accessibility / Screen Recording 授权后，权限引导浮层会根据当前运行进程的真实 preflight 状态及时退出，不再因为 stale TCC path 查询结果继续悬浮。 | 发布 `0.1.51`，`PermissionDiagnostics.current()` 合并 TCC 持久授权与 runtime preflight 正信号，并新增本机端到端脚本覆盖 `doctor` 已 granted 时 onboarding 快速退出的路径。 |
| 2026-05-13 | macOS 点击与输入稳定性 | 飞书 / Lark 会话列表点击不再误触右侧“完成”动作，中文、emoji 等富文本输入更稳定；同时 Chrome/GitHub 这类普通浏览器页面的 container/link 点击保持原有行为不退化。 | 发布 `0.1.50`，macOS `type_text` 按 grapheme cluster 批量投递 Unicode，并在 Electron 可设置输入框上优先写 `AXValue`；点击链路增加 synthetic row 左侧安全锚点、side action 过滤和 Electron-scoped 行级 `AXPress` 优化，同时用 Chrome/GitHub pinned repo 对照验证避免浏览器 WebArea 退化。 |
| 2026-05-11 | macOS 文件选择弹窗 | 上传/打开文件弹窗里右侧文件列表现在可被读取和点击，选择图片后 Open 按钮能正常触发，不再只能操作左侧目录。 | 发布 `0.1.49`，macOS AX snapshot 补上 `AXContents` / `AXVisibleChildren` 遍历，coordinate click 优先选择原生 `AXList` 子项，并让截图窗口在重叠 sheet 场景下优先绑定前台 open panel；补对应单元测试和 history。 |
| 2026-05-08 | MCP 结果大小控制 | Chrome / Electron 等复杂窗口返回截图时更不容易触发 Codex 的大结果降级，历史记录和上层工具消费里会继续保持正常的 `text + image` 结构，而不是把整个 MCP result 塞进 text 字符串。 | 发布 `0.1.48`，macOS `ScreenCaptureKit` 截图在编码为 MCP image block 前会按最大尺寸和目标字节数自适应缩小，并补测试锁住大图压缩、小图保真路径。 |
| 2026-05-08 | Smoke 测试静默运行 | 开发者运行 `./scripts/run-tool-smoke-tests.sh` 时不再被内部 fixture 的橙色测试窗口打断，回归验证更安静，也不会让用户误以为桌面上弹出了额外应用。 | 发布 `0.1.47`，smoke suite 默认以 headless 模式启动内部 fixture，并保留 fixture 在 `list_apps` smoke 路径里的可发现性。 |
| 2026-05-07 | 窗口不可用错误文案 | Lark / Chrome 等 no-window 场景下，开源版 `get_app_state` 的返回文本与官方 `computer-use` 当前输出一致，减少上层 prompt、测试和用户排查时的差异噪音。 | 发布 `0.1.46`，将 missing AX window 和 missing visible CGWindow 两条路径统一为 `Apple event error -10005: cgWindowNotFound`，并补单元测试锁住该官方风格文本。 |
| 2026-05-07 | 可见窗口匹配 | `get_app_state` 在 app 没有可见窗口、窗口已最小化，或 AX 窗口无法匹配到 on-screen CGWindow 时会更接近官方 `computer-use` 的 `cgWindowNotFound` 语义，避免返回没有截图坐标基础的半残状态。 | 发布 `0.1.45`，基于官方 `1.0.770` 逆向字符串中的 `cgWindowNotFound`、`noWindowsAvailable`、`matchingWindowNotFound` 和 `AXWindowMiniaturized` 线索，要求真实 app snapshot 同时满足未最小化 `AXWindow` 与可见 `CGWindow`。 |
| 2026-05-07 | 无可用窗口状态对齐 | 当 Lark / Feishu 这类 app 暂时没有可用 AX 窗口时，`get_app_state` 会明确返回不可用错误，不再输出只有 application / menu bar 的误导性树，后续工具不会拿到不可操作的 element index。 | 发布 `0.1.44`，对 focused window 和 first window 候选做 `AXWindow` 角色过滤，并要求真实 AX window 才渲染 accessibility tree；该行为与官方 `computer-use` 在相同 Lark 状态下的失败语义对齐。 |
| 2026-05-07 | WebArea 状态树结构 | Feishu / Lark 这类 Electron app 的 `HTML 内容` 区域会保留更接近官方 `computer-use` 的浅层 layout container 和分支结构，减少过度扁平化，便于后续按上下文定位消息、公告和输入区域。 | 发布 `0.1.43`，基于官方 `computer-use` `1.0.770` 对比和二进制字符串线索调整 WebArea generic wrapper elision：保留浅层容器和深层分支容器，同时继续压缩深层单子链噪声。 |
| 2026-05-07 | Electron 状态树细节对齐 | Feishu / Lark 消息列表里带头像或图片的紧凑行更接近官方 `computer-use`，会保留 `container -> text + image` 结构，后续点击和读树时更容易定位图片子节点。 | 发布 `0.1.42`，在短文本摘要容器含 image descendant 时将摘要渲染成 synthetic child text，并保留最多四个 image 子节点；补充 Lark 对比采样和单元测试。 |
| 2026-05-07 | Electron 状态树对齐 | Feishu / Lark 这类 Electron app 的 `get_app_state` 更接近官方 `computer-use`：消息列表、聊天输入框、侧边栏、菜单栏和 WebArea URL 会同时保留，内部图片资源 URL 不再泄漏到可读树里。 | 发布 `0.1.41`，结合官方 app 逆向线索启用 Electron accessibility 模式，调整 AX 遍历去重、短文本合并、menu bar 渲染、boolean tab 和 image/WebArea 格式，并补充 Feishu 对比验证。 |
| 2026-05-07 | Feishu / Electron 状态稳定性 | Feishu 这类 Electron/WebView app 的 `get_app_state` 更容易返回可操作的消息内容和输入框，不再只给截图却缺 UI tree 关键节点；截图捕获异常时也不会卡住整个状态读取。 | 发布 `0.1.40`，放宽 macOS AX tree 深度预算，压缩空 wrapper、过滤 `AXScrollToVisible` 和空字符串噪音，并为 ScreenCaptureKit 截图增加超时；同时让 smoke suite 直测当前构建产物。 |
| 2026-05-07 | macOS app 安全边界 | Chrome、终端、Atlas 和系统组件不再被硬编码 denylist 拦住，常规 app 自动化路径更少误伤；密码管理器仍保持内置阻止。 | 发布 `0.1.39`，将 macOS `AppSafetyPolicy` 收缩到 1Password、Bitwarden、Dashlane、LastPass、NordPass 和 Proton Pass，并同步测试、架构和安全文档。 |
| 2026-05-06 | npm 安装后的 app-agent 启动 | `npm install -g open-computer-use` 后，`open-computer-use doctor` 不会再因为本机残留旧 staging `.app` 而启动错副本并超时。 | 发布 `0.1.38`，当当前进程已经来自合法 `Open Computer Use.app` bundle 时，代理启动优先复用正在执行的 bundle，再回退到 LaunchServices / 标准安装目录发现的其它副本。 |
| 2026-05-06 | macOS 权限身份 | macOS 用户重新安装新版 npm 包后，只需要授权 `Open Computer Use.app`，不再要求给 iTerm / Terminal 单独授予 Accessibility 或 Screen Recording。 | 发布 `0.1.37`，将 `mcp`、`doctor`、`call`、`snapshot` 和 `list-apps` 通过 LaunchServices 启动的 app-agent 执行，让真实 AX / ScreenCaptureKit 调用落在 `.app` 权限主体上，并同步更新权限文案和版本源。 |

## 2026-04

| 日期 | 功能域 | 用户价值 | 变更摘要 |
| --- | --- | --- | --- |
| 2026-04-23 | Linux Codex MCP 安装 | Linux 用户现在可以按 `npm i -g open-computer-use`、`open-computer-use install-codex-mcp`、`codex` 的路径接入，不再手动编辑桌面 session 的 D-Bus / display 环境变量。 | 发布 `0.1.36`，Linux runtime 在启动 AT-SPI bridge 前会动态发现当前用户的 `/run/user/<uid>` session bus 和 display / Wayland 环境，Codex 配置继续保持 `open-computer-use mcp`。 |
| 2026-04-23 | 三端 npm 安装 | `npm i -g open-computer-use` 现在会根据当前 `os-arch` 调用对应的 macOS `.app`、Linux binary 或 Windows `.exe`，不再把 npm 分发锁死在 macOS。 | 发布 `0.1.35`，三个既有 npm 包都会内置 macOS、Linux、Windows runtime，由跨平台 Node launcher 选择 native runtime；`0.1.34` 的新增 platform package 方案因 npm 包名权限失败后被 supersede。 |
| 2026-04-22 | Gemini / opencode MCP 安装 | Gemini CLI 和 opencode 用户现在也能像 Claude Code / Codex 一样用仓库内置命令完成 `open-computer-use` 的 MCP 接入，不需要再手动查各自配置格式。 | 发布 `0.1.33`，新增 `install-gemini-mcp` 和 `install-opencode-mcp`，将 npm launcher、README 与共享配置 helper 一并补齐，并让 Gemini 默认 project-scope 配置不会污染仓库 git 状态。 |
| 2026-04-22 | 发布版本重新对齐 | GitHub Release tag、插件 manifest 和仓库内版本常量重新回到同一个版本线；后续本地安装、staging 和诊断不会再出现 “release 已是新版本，但产物仍显示旧值” 的混乱状态。 | 发布 `0.1.32`，在远端 `v0.1.31` 已存在的前提下，将 `plugin.json`、Swift 版本常量、smoke/test 初始化请求和 CLI helper 文档统一 bump 到 `0.1.32`，为下一次 release 保持单一版本源。 |
| 2026-04-22 | 视觉光标落点与空闲态收口 | Retina 窗口里的坐标点击更准确，visual cursor 在等待下一次动作时也更稳定、更接近官方观感。 | 发布 `0.1.31`，修复 screenshot pixel 到 window point 的映射，避免 `click({x,y})` 在高分屏上点偏；同时把 idle cursor 收敛为 30 秒停驻、保持压在目标窗口之上，并将等待态改成 anchored tip + tiny rotate wobble。 |
| 2026-04-22 | Windows runtime 预览与发版说明 | Windows 用户和后续开发者现在有了实验性 Computer Use runtime 起点；每次 GitHub Release 也会保留面向用户的变更摘要，不再只留下 changelog 链接。 | 发布 `0.1.30`，新增实验性 Go/PowerShell Windows runtime、构建脚本和文档；同时明确 release agent 在 bump 版本后必须检查 GitHub 自动 release notes，必要时手动补 `What's Changed`。 |
| 2026-04-22 | click 定向 fallback | 当目标 app 的 Accessibility 点击链路不完整时，`click` 现在会先尝试定向发送鼠标事件，不会立刻抢走用户真实鼠标；Finder 侧边栏这类场景也更容易真正点通。 | 发布 `0.1.29`，补上 `click` 的 `AX -> pid-targeted mouse event -> optional global pointer fallback` 顺序，优先尝试 `AXPress` / `AXConfirm` / `AXOpen`、子孙点击候选和命中点附近 hit-test，再把全局物理指针保持为显式 opt-in 的最后兜底。 |
| 2026-04-22 | 软件光标移动速度 | `click` / `set_value` 的 overlay cursor 默认移动速度不再显得过快，和 `Cursor Motion` 默认档及官方 spring endpoint-lock 时间保持一致。 | 发布 `0.1.28`，移除 runtime 里旧的距离压缩时长公式，默认 move 直接使用已恢复出的 `response=1.4` / `dampingFraction=0.9` / `dt=1/240` close-enough 时间 `343 / 240 = 1.4291667s`，并补回归测试和逆向文档。 |
| 2026-04-22 | Computer Use 工具对齐收口 | 9 个 Computer Use tools 的 schema、错误语义和默认非侵入输入路径进一步贴近官方；`press_key` 支持更多 xdotool alias。 | 发布 `0.1.27`，收口剩余工具 checklist：`perform_secondary_action` invalid action 错误改为官方形态，fixture `Raise` 不再准备全局物理指针输入，`press_key` 补齐 `BackSpace`、`Page_Up`、`Prior` / `Next`、`F1...F12` 和常见 `KP_*` alias，并把 execution plan 进度项具体化。 |
| 2026-04-22 | Computer Use 操作连续性 | 连续 `click` / `set_value` 不再反复从左下角 fresh cursor 起步，任务结束时也能显式清理 overlay；`scroll` / `drag` 默认路径进一步避免移动用户真实鼠标。 | 发布 `0.1.26`，基于官方 bundled app 复查把 visual cursor 改成约 5 分钟 idle 保留并接入 `turn-ended` 清理，同时将 `scroll.pages` 对齐为 number schema、required string 空值按 missing 处理，并把 `scroll` / `drag` 默认 fallback 改为 pid-targeted event。 |
| 2026-04-22 | set_value 可设置边界 | `set_value` 对 Sublime 这类不可直接设置的文本区域会返回清晰的 non-settable 错误，不再暴露底层 `-25200`。 | 发布 `0.1.25`，按官方 bundled app 的 settable accessibility element 语义，在写入前检查 `AXUIElementIsAttributeSettable(kAXValueAttribute)`，不可设置时不退到键盘、剪贴板或未公开文本替换接口。 |
| 2026-04-22 | click 非侵入默认行为 | `click` 的 AX 失败路径不再默认移动用户真实鼠标，多次点击也会优先复用可用的 AX action。 | 发布 `0.1.24`，基于官方包 click/EventTap 逆向结果，将全局物理指针 fallback 改成 `OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1` 显式 opt-in，并修正 `click_count > 1` 直接落入全局鼠标路径的问题。 |
| 2026-04-21 | CLI tool 编排 | 不接 MCP client 时也能直接通过 `open-computer-use call` 调用 9 个 Computer Use tools，并能用 JSON 数组在同一进程里编排连续动作。 | 发布 `0.1.23`，新增原生 `call` 子命令、共享 MCP/CLI tool dispatcher、`--calls` / `--calls-file` 序列执行和相关文档测试。 |
| 2026-04-21 | 软件光标运行时朝向 | 软件光标首次出现和移动时的可见朝向更贴近官方行为，上行、转向和落点姿态不再出现坐标系翻转造成的违和感。 | 发布 `0.1.22`，修正 runtime overlay 在 AppKit 全局坐标与 Cursor Motion y-down screen state 之间的速度/朝向转换，并补充回归测试锁定首次 `(0,0)` 起点和 render rotation 关系。 |
| 2026-04-21 | 软件光标视觉一致性 | `click` / `set_value` 期间显示的软件光标更接近 Cursor Motion 的参考渲染，首次出现、移动朝向和正式 app icon 的视觉边界更稳定。 | 发布 `0.1.21`，把 runtime overlay 切到共享的程序化 glyph renderer，修正初始朝向和 runtime 绘制方向，并同步收口 Open Computer Use app icon 的安全边距。 |
| 2026-04-20 | 安装器宿主依赖 | `open-computer-use install-codex-plugin` 不再额外依赖 `rsync`，插件安装路径更接近“只要 npm/Node 已可用就能跑”。 | 发布 `0.1.20`，把 plugin installer 里复制 plugin 目录和 `.app` bundle 的实现从 `rsync` 改成 Node `cpSync`，继续收口 `open-computer-use` 的安装器运行时前提。 |
| 2026-04-20 | 安装器运行时依赖 | `open-computer-use` 的一键安装命令不再因为系统 Python 版本太旧而失败，npm 全局安装后的首次接入路径更稳定。 | 发布 `0.1.19`，移除 `install-claude-mcp`、`install-codex-mcp`、`install-codex-plugin` 对 `python3` / `tomllib` 的运行时依赖，统一改为随 npm 包分发的 Node helper 处理配置读写。 |
| 2026-04-20 | macOS 分发签名与公证 | `Cursor Motion` 的下载 `.dmg` 现在补齐了 Apple notarization 要求的 hardened runtime，release 链路离标准 macOS 分发更近了一步。 | 发布 `0.1.18`，修复 `Cursor Motion.app` 在 notarization 前缺少 hardened runtime 的问题；Developer ID 签名现在会显式启用 `codesign --options runtime`，用于新的 release 重跑。 |
| 2026-04-20 | macOS 分发签名与公证 | `Open Computer Use` 的 release `.app` 已经能走统一的 `Developer ID Application` 签名链，`Cursor Motion` 的公证工作流与演示视频入口也已接入仓库。 | 发布 `0.1.17`，接通 `Developer ID Application` 证书导入、统一签名和 `Cursor Motion` 的 notarization 工作流，README 也补了 `Cursor Motion` 的演示视频入口；但该版本的 `Cursor Motion` `.dmg` 仍因缺少 hardened runtime 未通过 Apple notarization。 |
| 2026-04-20 | Open Computer Use 开发态身份 | 本地 debug/dev 调试构建不再和正式发布版在系统权限列表里混成同名对象，开发授权与正式分发边界更清楚。 | 发布 `0.1.16`，CI release 回退到原来的 ad-hoc 打包路径，不再要求 GitHub Actions 导入开发证书；本地非 release 构建统一改成 `Open Computer Use (Dev).app` 和 `com.ifuryst.opencomputeruse.dev`，权限发现也会在 dev 运行态优先绑定当前 dev app。 |
| 2026-04-20 | Open Computer Use 权限身份 | 从 npm、brew、DMG 或本地构建安装后，`Open Computer Use.app` 的权限身份现在更容易收口到同一条签名链，不会再默认把 npm 路径当成唯一稳定授权目标。 | 发布 `0.1.15`，给 `Open Computer Use.app` 的打包链路补上统一 codesign 入口，CI release 支持通过 GitHub Actions secrets 导入证书后统一签名；权限发现也改成按 bundle identity 搜索当前运行副本、`/Applications`、npm 和 Homebrew 安装位置。 |
| 2026-04-20 | Cursor Motion 打包一致性 | Releases 里的 `CursorMotion.dmg` 现在会和 `swift run CursorMotion` 更一致，不再因为缺少官方 cursor 资源而退回更锯齿、朝向也更差的 fallback glyph。 | 发布 `0.1.14`，修复打包 `.app` 时没有把官方 `official-software-cursor-window-252.png` 带进 bundle 的问题；`Cursor Motion` 现在会优先从 `Bundle.main` 读取这张图，DMG 打包脚本也会把它复制进 `Contents/Resources`，并显式打开高分屏渲染。 |
| 2026-04-20 | Cursor Motion 与发版链路 | Cursor Motion 作为独立 demo 的命名和入口更统一，同时 release tag 现在可以直接产出可下载的 macOS `.dmg`。 | 发布 `0.1.13`，把 `StandaloneCursorLab` 统一更名为 `Cursor Motion` / `CursorMotion`，同步中英文 README 与架构文档，并新增 tag 驱动的 `CursorMotion-<version>.dmg` GitHub Releases 发布链路。 |
| 2026-04-19 | 权限浮窗细节收口 | `Allow` 后的引导浮窗动效更连贯，且在系统设置窗口稳定后能自动落到正确位置，不需要用户手动点一下再归位。 | 发布 `0.1.12`，补齐权限 panel 的 source-to-target 入场动画、返回按钮，以及动画结束后的持续 re-anchor，修复 release workflow 因 npm 版本仍停在 `0.1.11` 而发布失败的问题。 |
| 2026-04-18 | 权限浮窗与文档入口 | 第一次冷启动系统设置时权限浮窗能直接出现，仓库根目录也重新补回中文文档入口。 | 发布 `0.1.11`，修复首次 `Allow` 冷启动 `System Settings` 时辅助浮窗需要切窗后才显示的时序问题，并新增根目录 `README.zh-CN.md` 承载中文说明。 |
| 2026-04-18 | 权限身份与 onboarding | npm 安装后的权限身份更稳定，已授权用户不会被重复弹窗打扰。 | 发布 `0.1.10`，统一 bundle identifier 为 `com.ifuryst.opencomputeruse`，让权限检测兼容路径型 TCC 记录并优先认 npm 全局安装后的 app；同时让 `doctor` / 默认启动在权限齐全时不再弹出 onboarding，完成授权后自动关窗。 |
| 2026-04-17 | 发布稳定性 | release workflow 不再因为 Xcode 26 的 CoreFoundation 类型检查而在构建阶段提前失败。 | 发布 `0.1.9`，修复权限引导窗口里 `AXUIElement` 属性读取在 `macos-26` / Xcode 26.2 下的编译错误，恢复 npm release artifact 构建链路。 |
| 2026-04-17 | 权限引导与安装 | 权限授权浮窗在 `Allow` 后不再掉到屏幕底部，且仓库继续提供稳定的一键安装/发布版本。 | 发布 `0.1.8`，收口 `System Settings` 跟随 panel 的定位修复，并同步更新插件、CLI、smoke/test 与发布文档中的版本号。 |
| 2026-04-08 | 模板仓库 | 提供了一套可直接用于新项目启动的 Agent-first 基础模板。 | 补齐了 AGENTS 入口、execution plan、history、release note、CI/CD 和供应链安全骨架。 |
| 2026-04-17 | 开源 computer-use | 提供了一版可本地运行、可回归验证的 Swift `computer-use` MCP server。 | 新增 Swift package、9 个 tools、fixture app、smoke suite、`doctor`/`snapshot` 诊断入口和对应架构文档。 |
