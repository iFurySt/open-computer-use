# Linux 隐藏控件

`get_app_state` 不读取既非 `SHOWING`、也没有位置的子树：关闭的菜单、未实现的堆叠页面。它们不出现在 tree 里，值也不会被读出，所以不会为几百个不在屏幕上的节点发 D-Bus 请求。控件显示后，下次观察照常读取。

toolkit 放在屏幕外标记位置、但仍报告 `VISIBLE` 的节点会保留：GTK3 把滚出列表的行和未显示的标签页放在 `INT32_MIN`，它们仍可滚动或切换到。这类行在 tree 中标为 `(offscreen)`，不带 `Frame`。窗口被其他窗口遮挡、或在另一个工作区时，`SHOWING` 会清除而 `VISIBLE` 保留，此时按可见处理。

GTK 可以把焦点移到未显示的标签页，写入后甚至能读回相同的文本。遇到标为 `(offscreen)` 的输入框，`click`、`type_text` 和 `set_value` 会报错。先切到对应标签页或滚动到输入框，再获取状态并操作。仅缺少位置时不会触发这项检查。

旧的 `OPEN_COMPUTER_USE_LINUX_LIGHTWEIGHT_HIDDEN` 开关不再需要，设置它不会改变结果。

## 测试

```sh
(cd apps/OpenComputerUseLinux && go test ./...)
```

真实 GTK 测试复用 [私有 D-Bus / Xvfb 环境](linux-action-read-back.md)，不需要完整桌面或虚拟机：

```sh
(cd apps/OpenComputerUseLinux && go build -o /tmp/ocu-hidden-test .)
bash scripts/run-linux-read-back-smoke.sh /tmp/ocu-hidden-test --hidden-checks
```

脚本用两个 GTK 标签页验证越界点击被拒绝、点击隐藏输入框不会转移焦点，以及应用主动把焦点移到隐藏页后两个输入框的内容都不会被改写。切换标签页后再检查输入框的位置、值和正常的动作回读。
