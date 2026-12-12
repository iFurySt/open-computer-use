# Linux 点击与输入目标检查

处理 #221 和 #222。在隔离的 X11 桌面上，v1.1.6 会把越界点击送到另一个 GTK 窗口。v1.1.7 已拒绝这两次整数点击，但仍接受负小数。点击隐藏页输入框即使报错，也会通过 GrabFocus 转移焦点，随后的输入会写到隐藏页。

- `clicks.go` 在激活窗口前核对原始坐标和取整后的落点。拖动和弹出菜单的路径不变。
- `writes.go` 和 `clicks.go` 在点击、输入和设值前检查 AT-SPI 的屏幕外标记。换行后若焦点转到隐藏框，停止输入并提示前面的内容可能已送达。
- `scripts/tests/linux-read-back-smoke.py` 用 GTK 主动切换焦点，检查两个输入框的实际内容。行为说明见 [Linux 隐藏控件](../../linux-hidden-details.md)。

Linux Go 测试和 GTK 3 / Xvfb 回归通过。另用 CLI 和 MCP 验证第二个窗口没有收到越界点击、正常点击与输入可用。没有在 Xed 或 Wayland 上实测。
