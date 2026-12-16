## 2026-12-14 21:17 | Computer Use 桌面任务执行规格

### 用户诉求

在 cherry-computer-use 仓库记录从 Mail 任务暴露的问题及改进路线，沿用用户现有的操作要求，不增加模式选择。

### 文档变更

- 在[产品规格索引](../../product-specs/index.md)登记[桌面任务执行提案](../../product-specs/computer-use-task-execution.md)，区分派发回执、控件变化、提交和业务结果。
- [执行计划](../../exec-plans/active/20261214-computer-use-task-execution.md)分别列出原生、SDK 和下游宿主的工作、验证方法及回退条件。

首轮只形成提案。之后用户要求开始实现。

### 2026-12-14 21:31 首批 SDK 与原生变更

- [协议](../../../protocol/README.md)与 [SDK 客户端](../../../packages/sdk/src/computer-use.ts)按需协商窗口枚举能力，检验查询和观察的窗口归属。旧客户端继续获取原有能力集合。
- [macOS 运行时](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKDesktop.swift)按应用会话枚举窗口，派发前检查元素归属。[Go 运行时](../../../packages/runtime-go/desktop.go)明确拒绝未支持的枚举。
- [控件定位器](../../../packages/sdk/src/locator.ts)使用新观察解析目标，拒绝歧义和不完整的写入，区分执行回执与字段回读，并提供可取消的单次和连续验证。未改动宿主策略。
- SDK 类型检查及 63 项测试通过。Swift 共 555 项，跳过 18 项，无失败。Go 竞态测试、7 项原生协议测试、AppKit 双窗口实测、工具与光标 smoke、macOS arm64 本地安装验证通过。范围与待办见[执行计划](../../exec-plans/active/20261214-computer-use-task-execution.md)。

### 2026-12-14 21:47 原生控件查询与分页

- [原生查询](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKControlQuery.swift)复用有界 AX 树，在发送前筛选控件并限制返回量。分页固定在一份观察上，会话、窗口、查询参数、快照或令牌不匹配时拒绝续读。原生层也拒绝对歧义或截断结果派发元素写入。
- [定位器](../../../packages/sdk/src/locator.ts)优先使用协商得到的原生能力，保留旧运行时的首次本地筛选。权限失败、取消和过期游标直接返回给调用方。
- [窗口恢复](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/BackgroundWindowRecovery.swift)处理关闭期间 AX 引用和系统窗口列表不同步的问题，只复查身份，不重试输入。
- [签名桌面测试](../../../protocol/macos-desktop-live.test.mjs)分别启动键盘、同名窗口与搜索框用例。独立观察之间比较控件语义，同一快照内检查元素与游标。原有后台键盘路径曾出现部分文字未投递，增加输入前的独立选区检查，保留完整文字回读。未更改按键时序，仍需跟踪偶发丢字。
- SDK 类型检查和 69 项测试通过，Swift 共 560 项，跳过 18 项，无失败。Go 竞态测试、7 项原生协议测试、工具与光标 smoke 均通过。签名开发包 3 组 AppKit 用例连续两轮通过。macOS arm64 临时签名构建通过本地干净安装和 ESM/CJS 启停验证，未发布。样本度量与剩余范围见[执行计划](../../exec-plans/active/20261214-computer-use-task-execution.md#进度和决策)。

### 2026-12-14 22:56 窗口身份与提交核验

- [原生窗口绑定](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKDesktop.swift)在应用会话内比对 AX 身份，覆盖枚举、显式窗口观察、查询、续读、窗口放置和派发。ID 复用通过不同 AX 对象模拟验证。
- [定位器与窗口条件](../../../packages/sdk/src/locator.ts)区分字段回读与独立提交证据。多条件验证只使用同一快照，连续采样拒绝重复快照，变化的反例不再误报为稳定失败。同步了[SDK 说明](../../../packages/sdk/README.md#verifying-application-state)与[协议说明](../../../protocol/README.md)。
- [桌面测试](../../../protocol/macos-desktop-live.test.mjs)新增独立 AppKit 筛选和延迟加载场景，确认提交一次。首次全量复跑出现文档内容变化、窗口启动超时和锁屏拒绝，桌面恢复后四组全部通过。实际 Mail 和宿主工具选择仍需联合验收。
- SDK 类型检查、73 项 SDK 测试、7 项原生协议测试通过。Swift 共 561 项，跳过 18 项，无失败。
- macOS arm64 本地临时签名包通过隔离安装和 ESM/CJS 启停测试。另从 SDK 压缩包的两个入口回放提交与连续核验。未发布。

### 2026-12-14 23:29 派发通道与部分输入

- [原生动作](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKDesktop.swift)按需返回最终派发通道。SDK 传入的 `allowGlobalInput` 参与点击、滚动与拖拽决策。进程环境不再能单独开启 SDK 全局指针。
- [SDK 客户端](../../../packages/sdk/src/computer-use.ts)协商 `actionDelivery`，校验扩展回执归属，保留旧方法及调用顺序。[定位器](../../../packages/sdk/src/locator.ts)新增只读选区替换核验。
- [原生读回](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SetValueReadBack.swift)在有稳定证据时识别部分写入。[AppKit 测试](../../../protocol/macos-desktop-live.test.mjs)确认只写入一次，另测混合文本输入的连续回读。
- 79 项 SDK 测试、7 项协议测试、5 组 AppKit 实测和 Go 竞态测试通过。Swift 共 563 项，跳过 18 项，无失败。详细边界与遗留问题见[执行计划](../../exec-plans/active/20261214-computer-use-task-execution.md#进度和决策)。
- macOS arm64 临时签名原生包通过隔离安装与 ESM/CJS 启停验证。仓库检查及 Changesets 检查通过，未发布。

### 2026-12-14 23:52 增量观察与大树查询

- [窗口观察器](../../../packages/sdk/src/ax-observer.ts)按最近的完整公开视图比较元素、顺序及焦点。旧基线、观察不完整或差分过大时返回带原因的有界视图。每次读取刷新快照引用。[定位器](../../../packages/sdk/src/locator.ts)对同一帧的多项检查共享层级校验，保留乱序输入兼容性。
- [原生协议](../../../protocol/README.md)新增可协商的只读观察。macOS 省去文本大纲并返回可证明的窗口内焦点，旧运行时保持原有观察路径。已知被隐藏的网页内容不参与差分。Windows 和 Linux 运行时声明不支持该扩展。
- [AppKit 样例](../../../protocol/macos-desktop-live.test.mjs)与同一份原生快照逐项比对。首次整组运行一次回退原因未记录。另用合成树复现整窗平移时的冗余数据，改为仅发送新边界和位置，实测前加入稳定帧检查。详细数据和局限见[执行计划](../../exec-plans/active/20261214-computer-use-task-execution.md#进度和决策)。
- SDK 类型检查、89 项 SDK 测试、7 项原生协议测试、6 组 AppKit 桌面测试和 Go 竞态测试通过。Swift 共 563 项，跳过 18 项，无失败。SDK 压缩包的 ESM 和 CommonJS 入口各完成 1,000 帧固定种子回放。未接入宿主，未测量实际模型成本。
- macOS arm64 临时签名原生包通过隔离安装及 ESM、CommonJS 启停测试，已恢复签名开发包。仓库检查、文档链接、差异格式和 Changesets 检查通过。未发布。

### 2026-12-15 13:16 条件派发与连续输入

- [SDK 定位器](../../../packages/sdk/src/locator.ts)新增可选的版本条件。[窗口观察](../../../packages/sdk/src/window-observation.ts)统一窗口绑定和层级检查。私有读取与最新完整基线不一致时拒绝写入，保留原有公开差分。补充[用法与限制](../../../packages/sdk/README.md#conditional-locator-actions)。
- [macOS 运行时](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKDesktop.swift)修复保留键盘目标时在同一窗口内向其他输入框发送文字的问题。修复前实测第二个字段被修改，修复后原生拒绝派发，两个字段都保持原值。增加真实应用动作前的权限与桌面检查。
- [桌面验收](../../../protocol/macos-desktop-live.test.mjs)同时覆盖窗口尺寸变化、同名应用重启、基线漂移和显式观察后的引用失效。[Go 故障注入](../../../packages/runtime-go/perform_test.go)验证拒绝、取消、部分执行后的回执与停止边界。宿主审批、共享桌面与真实 Mail 仍待联合验收。
- SDK 类型检查和 94 项测试、7 项原生协议测试、10 组签名 AppKit 桌面测试及 Go 竞态测试通过。Swift 共 563 项，跳过 18 项，无失败。
- macOS arm64 临时签名包通过隔离安装和 ESM、CommonJS 启停验证。SDK 压缩包两个入口均通过旧版本拒绝和新版本单次写入回放。已恢复签名开发包。仓库检查和 Changesets 检查通过，未发布。

### 2026-12-15 13:29 输入中断、释放与焦点复核

- [macOS SDK](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKDesktop.swift)将取消传到同步输入检查点。在全局指针激活窗口和后台键盘准备焦点前检查中断。修复已停止的应用导致后续桌面请求都被拒绝的问题。[定向输入](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/InputSimulation.swift)逐段核对已知焦点，按下前准备释放事件，中断时按逆序恢复修饰键状态。
- [后台键盘](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SkyKeyboardSimulation.swift)保留合成焦点撤销失败。停止或关闭不能覆盖已知清理失败。[客户端](../../../packages/sdk/src/connection.ts)优先返回原生清理错误。模拟取消和超时，旧代码误报普通取消，新代码返回清理未确认并关闭连接。
- [签名 AppKit 回归](../../../protocol/macos-desktop-live.test.mjs)复现并修复首字符可见后取消无效，以及输入中途焦点变化后余文写入第二个字段。真实拖拽释放仅向测试进程发事件。组合键、撤权和焦点释放失败使用故障注入。没有监控全局键盘或变更系统授权。
- SDK 类型检查和 96 项测试、7 项原生协议测试、14 组签名 AppKit 桌面测试通过。Swift 共 568 项，跳过 18 项，无失败。SDK 压缩包的 ESM 与 CommonJS 入口均在模拟运行时超时后保留清理错误并拒绝新请求。
- macOS arm64 临时签名包通过隔离安装和两种模块入口的启停验证。恢复签名开发包。未发布，尚未验证外部活动来源、跨任务调度或真实 Mail。

### 2026-12-15 14:03 私有客户端之间的窗口活动

- [协调器](../../../packages/sdk/src/desktop-coordinator.ts)在同一进程内按原生应用与窗口身份关联显式加入的 macOS 客户端。保留私有运行时，拒绝并发干扰性操作，允许后台读和停止。通知只包含窗口、来源与时间范围。清理未确认时拒绝后续干扰性操作。
- [观察器](../../../packages/sdk/src/ax-observer.ts)增加活动代次比较。[双客户端实测](../../../protocol/macos-desktop-live.test.mjs)先验证同值写回能绕过原快照检查，再验证旧引用拒绝、重新观察和双向通知。可信宿主报告外部输入后，原生取消能停止在途长文本。外部信号由测试注入，未监听全局键盘或接入宿主。
- [SDK 说明](../../../packages/sdk/README.md#coordinating-private-clients)记录接入及授权边界。SDK 类型检查、106 项 SDK 测试、7 项原生协议测试及 16 组签名 AppKit 测试通过。新 SDK 压缩包配合已有 macOS arm64 原生包通过隔离安装和 ESM、CommonJS 启停。未修改原生代码，未发布。

### 2026-12-15 15:24 macOS 派发前的输入避让

- [任务配置](../../../packages/sdk/src/computer-use.ts)先固定启动参数，确认运行时支持后启用 [inputGap](../../../packages/sdk/README.md#waiting-for-a-gap-in-desktop-input)。修复异步解析路径时调用方修改参数会改变实际配置的问题。旧版本无法确认支持时拒绝启用，Go 运行时区分非法参数与不支持。
- [macOS 运行时](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKInputGap.swift)仅查询全桌面距最近输入的时长，不保存按键或返回时间。等待期间[会话](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKSession.swift)允许后台读取、取消、停止和关闭。超时、采样异常及目标复核后重新活跃均可阻止派发。
- [签名 AppKit 测试](../../../protocol/macos-desktop-live.test.mjs)使用真实 Quartz 采样在测试窗口读取并写入一次。[会话测试](../../../packages/OpenComputerUseKit/Tests/OpenComputerUseKitTests/SDKSessionTests.swift)注入持续活动、未知状态和恢复信号。没有进行物理键鼠归因或 Mail 联调，仍需宿主复核授权和在途外部活动。
- SDK 类型检查、107 项 SDK 测试、9 项原生协议测试、17 组签名 AppKit 桌面测试和 Go 竞态测试通过。修正权限提示测试中信号量释放导致的崩溃后，21 项会话测试及完整 Swift 套件通过，共 573 项，跳过 18 项，无失败。
- macOS arm64 临时签名包通过隔离安装，ESM 与 CommonJS 均验证启用输入避让及普通启停。恢复签名开发包后复测受保护的窗口写入通过。仓库检查及 Changesets 检查通过，未发布。

### 2026-12-15 15:39 窗口指针活动与在途输入

- [macOS 进程监听](../../../packages/OpenComputerUseKit/Sources/OpenComputerUseKit/SDKPointerActivity.swift)通过显式任务参数启用。仅记录已观察窗口的按钮按下及可归因的滚动，排除当前进程，不订阅键盘或移动事件。停止和关闭移除监听。原生层拒绝旧动作和游标，并能中断在途输入。
- [协调器](../../../packages/sdk/src/desktop-coordinator.ts)合并原生与宿主通知。复现并修复旧通知晚于新观察返回时的误失效。[增量观察](../../../packages/sdk/src/ax-observer.ts)使用不透明的窗口活动版本，在内容相同且未主动轮询时仍能拒绝旧条件。
- [签名桌面测试](../../../protocol/macos-desktop-live.test.mjs)中，测试应用仅向自身发送带有窗口标识的合成点击。验证通知、旧快照拒绝、重读后单次写入与长文本中断。合成滚轮事件未携带可信窗口标识，没有据此推断目标。监听中断和来源混合使用故障注入。未验证物理输入或实际系统撤权，未改动系统权限。
- SDK 类型检查、111 项 SDK 测试、10 项原生协议测试、19 组签名 AppKit 测试及 Go 竞态测试通过。Swift 共 575 项，跳过 18 项，无失败。
- macOS arm64 临时签名包完成隔离安装、ESM 与 CommonJS 启停及能力声明检查。恢复开发包时首次签名缺少时间戳，重新签名后严格校验和窗口活动测试通过。仓库检查与 Changesets 检查通过，未发布。

## 2026-12-15 16:10 | Windows 和 Linux 桌面任务

- 用户负责真机测试。本轮只在开发机运行自动化检查和交叉构建，未操作用户桌面。
- [Go 运行时](../../../packages/runtime-go/README.md)补齐选窗、分页查询、紧凑观察和派发回执。复用 SDK 定位、核验和协调器。Windows 与 X11 增加输入避让，Wayland 拒绝启用。窗口级指针监听仍限 macOS。
- SDK 类型检查与 113 项测试通过。共享运行时、Windows 与 Linux 模块的宿主机 Go 竞态测试和静态检查通过。四个 x64 和 arm64 目标构建成功。模拟驱动通过从 SDK 到 Go 运行时的双客户端回归。实际 UIA 和 AT-SPI 行为待[真机验收](../../../protocol/fixtures/README.md#windows-and-linux-window-checks)。

## 2026-12-15 16:27 | 合入窗口选择基线后的兼容性检查

- 基于已合入的 #40 保留 `windowSelection` 和 `listWindows` 的数组响应，另用 `getWindowInventory` 返回完整性和会话信息。Go 运行时在客户端协商扩展后才向普通快照提供共享窗口标识。
- 保留原有窗口资格检查。补充旧调用、跨客户端失效与协商前后的快照字段回归。SDK 类型检查通过，114 项 SDK 测试通过。Swift 577 项中跳过 19 项，无失败。三个 Go 模块竞态测试、静态检查和四个目标交叉构建通过。
- 更新[真机测试入口](../../../protocol/fixtures/device-test.mjs)及本地测试包。模拟驱动验证双客户端流程，合入基线后未重跑签名 AppKit 场景，Windows 和 Linux 真实桌面待验收。
