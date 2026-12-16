# 新增桌面能力与接入边界

Cherry 从上游 `bef6c05` 按功能移植，后续选取至 `9cd68cd` 的桌面修复。保留协议 v2、应用会话、CDP、Linux Go/Wayland 和 Changesets 分发。虚拟屏、窗口停放与对应 SDK 选项已移除。

## 平台能力

| 能力 | macOS | Windows / Linux |
| --- | --- | --- |
| 控件树、截图、两者同时采集 | 支持 | 支持 |
| 可见控件优先的有界树读取 | AX 批量读取和缓存 | UIA 缓存 / Go AT-SPI 有界规划 |
| `query`、`selectText` | SDK 和 CLI/MCP | 明确返回不支持 |
| PNG / JPEG / WebP、尺寸与 JPEG 质量 | 支持 | 继续 PNG，拒绝 macOS 专用截图设置 |
| 目标窗口、后台键盘、Locked Use | 支持下述显式调用 | 明确返回不支持，保留原有平台/CDP 输入 |

macOS 的 CLI/MCP 现在有 11 个工具；Windows 有 10 个，Linux 有 9 个。能力可用性通过 SDK `getCapabilities()` 查询；权限、目标应用实现和系统版本仍影响真实执行。

Windows 另吸收了目标 HWND 截图、写值读回、UIA 缓存、密码/Chromium 选区保护、元素完整身份与定向按键校验、PowerShell 隐藏启动及动作完成/后续观察失败的区分。后续补齐上游 `5136415` / `4dbaa7a` 的物理 DPI、滚轮屏幕坐标和方向、经典子控件命中，并修复已有宿主应用指针路径的多显示器坐标归一化。保留 Cherry 的 UWP/CDP 路由；这些修复不表示新增 Windows 全局输入模式。

Linux 将按需采集、可见控件优先和密码保护移植到 Go AT-SPI 引擎，保留 X11/Wayland/CDP 实现；CLI 写值保留首尾空白，点击文本控件时优先 click，避免误用 activate 提交表单。上游 Python 后端没有引入。新增改动的 Windows 混合 DPI 与 Linux 真实桌面验收仍独立进行。

## SDK 调用

所有动作仍绑定 `appSessionId`、`snapshotId` 与该快照的 `elementId`。查询结果中的匹配项在 `result.snapshot.tree.elements` 中，后续动作使用 `result.snapshot.id`。新查询或观察替换旧元素引用；跨应用、旧快照及已停止的会话均拒绝操作。

```ts
const result = await computer.query({
  appSessionId: session.id, text: '发送', role: 'button', exact: true,
  limit: 20, maxNodes: 500
})
// result.truncated / stopReason / visitedNodes 区分预算耗尽与搜索完成。

const state = await computer.getAppState({
  appSessionId: session.id, includeAX: false,
  screenshot: { format: 'jpeg', maxDimension: 1280, jpegQuality: 0.8 }
})
```

`includeAX` / `includeScreenshot` 默认均为 true，不能同时为 false。未请求的通道不采集，分别返回 `OBSERVATION_NOT_REQUESTED` / `CAPTURE_NOT_REQUESTED`；只截图不会留下旧 AX 引用。返回图片使用真实 MIME 与像素尺寸，坐标输入按这些像素映射。WebP 为无损编码，`jpegQuality` 仅影响 JPEG。SDK 配置来自本次调用，不读取 CLI 用户的截图配置。

`query` 需要 `text` 或 `role`，默认最多 20 个结果、检查 500 个节点，上限分别为 100 / 5000；`stopReason` 为 `complete`、`limit`、`max_nodes`、`timeout`、`ax_error` 或 `text_limit`。查询不会截图，也不把 CLI 高位索引 registry 暴露给 SDK。

```ts
await computer.act({
  type: 'selectText', appSessionId: session.id, snapshotId: snapshot.id,
  elementId: field.id, text: '目标文字', prefix: '前文', suffix: '后文',
  selection: 'text' // 另有 cursor_before / cursor_after
})
```

文本选择按 UTF-16 选区匹配并读回确认；密码字段、歧义或不支持的文本控件拒绝执行。`perform()` 同样支持该动作，执行后不自动观察。

macOS `windowId` 可限定查询和观察的原生窗口；身份必须仍属于目标进程。默认观察不激活。`keyMethod: 'skyKey'` 显式选择窗口定向后台键盘；默认 `auto` 保留 Cherry CDP 优先路由，原生键盘回退要求快照窗口仍为应用焦点窗口。已投递或结果不确定时不切换通道重发。跨 Space、遮挡状态由原生引擎维护，效果取决于应用是否接受后台输入。

明确窗口观察与查询只接受该窗口内的焦点和选区，不会带出同应用另一文档的选中文字。窗口查找包括 `AXSheets` 中失去焦点的原生文件弹窗。

## 任务资源与关闭

```ts
const computer = await ComputerUse.start({
  taskOptions: { lockedUse: true }
})
try {
  const app = await computer.resolveApp({ query: 'TextEdit' })
  const session = await computer.openAppSession({ appId: app.id })
  await computer.getAppState({ appSessionId: session.id })
} finally {
  await computer.close()
}
```

Locked Use 默认关闭，需显式启用。`configureTask` 是协议 v2 的可选扩展，在初始化后、打开应用前调用；不传 `taskOptions` 的现有客户端不发送该请求。旧后端无法满足显式任务配置时，启动失败并清理所属进程。

应用会话持有窗口遮挡维护状态，任务私有 app agent 持有 Locked Use 租约。停止单应用只释放该应用的资源，关闭任务时确认重锁和保护释放。

申请租约前登记取消令牌。观察失败或取消时恢复本次新增的遮挡状态。拥有者退出后，私有恢复进程通过继承管道的 EOF 触发清理。

## CLI 配置与 Locked Use 组件

- `doctor --json` 非交互输出权限诊断；`locked-use status --json` 输出组件就绪状态。
- `get_app_state` 接受 `include_ax`、`include_screenshot`。Windows 可通过 `list_windows` 获取 `window_id` 并指定观察窗口。macOS 的 `query` 支持 `window_id`，另有 `select_text` 和键盘 `key_method: auto|sky_key`。
- macOS CLI 截图配置位于 `$XDG_CONFIG_HOME/cherry-computer-use/config.json`，默认 `~/.config/cherry-computer-use/config.json`。`OPEN_COMPUTER_USE_CONFIG_FILE` 可指定绝对路径；环境变量覆盖文件值。

```json
{
  "image": { "format": "webp", "maxLongEdgePixels": 1280, "jpegQuality": 0.8 }
}
```

Locked Use 的内核身份校验需要 macOS 14.4 或更新版本，用户还需在 `locked-use settings` 中明确安装、启用和验证系统组件，SDK opt-in 本身不安装或申请管理员权限。Broker、Guardian、AuthorizationPlugin 与 installer 使用 `com.cherryai.cherrystudio.computer-use.locked-use.*` 身份；安装路径为 `/Library/Application Support/CherryComputerUse/LockedUse`，认证插件为 `CherryLockAuth.bundle`，不复用上游身份。物理接管、断连或任务关闭会终止租约，等待动作排空、重锁和保护释放。

HID 监控逐设备打开，允许部分设备被独占，但要求可观察设备覆盖全部输入类别。设备变化、启动期间已有输入或 Input Monitoring 被撤销时停止准备或终止租约；每次 HID 回调只检查已缓存状态，权限由健康检查轮询。Guardian 的 `--input-monitor-probe 5` 可单独诊断设备覆盖和活动计数，不创建遮罩、不锁屏、不解锁，不输出键值或设备身份。该探针不能代替 Karabiner 开启、Secure Input、完整锁屏和物理接管验收。

`build-open-computer-use-app.sh` 的 `OPEN_COMPUTER_USE_INCLUDE_LOCKED_USE=auto|0|1` 默认仅在使用 Developer ID Application 签名身份的 release 构建中捆绑四个组件。组件必须使用 Developer ID Application 证书，拒绝 ad-hoc 和 Apple Development；组件先独立签名，外层签名保留它们的 identifier 和 hardened-runtime 标志，`verify-locked-use-bundle.sh` 检查架构、签名与 Team ID。构建不会安装或启动系统服务。libwebp 依赖固定为 1.6.0，许可证随 app 和 npm 平台包分发。

## 验证边界

自动验证覆盖查询预算与引用归属、文本选择、采集通道跳过、编码、树预算、Windows 目标身份、Linux 密码字段与控件预算、Locked Use 状态机/IPC/拒绝路径、SDK 清理和打包。见[接入计划](../exec-plans/completed/20261113-upstream-feature-adoption.md)和[任务历史](../histories/2026-11/20261109-0542-upstream-reconciliation.md)。

后续真实 fixture 验证覆盖后台选区隔离、原生保存弹窗、SDK 停止恢复和拥有者 SIGKILL 后的窗口恢复；Developer ID 组件完成构建、签名和离线身份校验。结果与边界见[恢复计划](../exec-plans/completed/20261113-desktop-resource-recovery.md)。

授予权限后，签名 app agent 经公开 TypeScript SDK 完成真实 AppKit 窗口的 PNG/JPEG/WebP 截图、尺寸限制、图像解码与非空内容检查，以及 query/selectText/skyKey 中文和 emoji 输入读回、停止和关闭清理。Chrome 被完全遮挡时的定向键盘回归也通过，前台应用/窗口焦点和真实鼠标保持不变。可重复入口见[协议验收](../../protocol/README.md#macos-signed-desktop-acceptance)。这些结果不证明跨 Space 或某个专属截图回退路径。

正式发布仍需分别确认：签名组件安装/升级/卸载、锁屏完整循环及物理接管、暗屏恢复、多物理显示器/跨 Space，以及 Windows/Linux 真实桌面。单测、headless fixture、签名校验与这些实机结果不能互相替代。
