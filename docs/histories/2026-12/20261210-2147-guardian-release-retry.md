# 手动解锁后旧 Guardian 撤罩与断线恢复

用户要求恢复手动解锁、收集现场信息并准备修复。现场的系统组件为 1.1.3。比对一分钟的 Broker 日志与离线测试后，发现它符合 #158 已修复的终态报告拒绝。清理旧遮罩后已观察到同一控制台解锁，Guardian 未再出现。旧服务仍未确认双保护退出，不能把系统恢复登录算作 Locked Use 完整可用。取证摘要与边界见[故障回放](../../locked-use-incident-replay.md)。

在本次同步的主线上补测传输中丢失撤罩回复。修复前，空闲后的断线处理抛出 clientUnauthorized，两次重连的回复都没有释放指令。修复后，Broker 只停止状态机仍持有的租约；它向重连的原 Guardian 重发已批准的释放命令，不重发解锁或许可。测试验证错误身份和租约不能领取命令、系统已解锁后不会再重锁、双方退出确认前不能开始新租约。

变更集中在 `LockedUseBrokerCoordinator` 和 `LockedUseIncidentReplayTests`。运行 `OPEN_COMPUTER_USE_TEST_POWER_ASSERTIONS=1 swift test --filter 'LockedUse|GuardianInput'`，167 项通过。未安装或更新系统服务，未为测试再次锁定桌面。
