# Retire macOS agent display

The requested preview belongs in chat. Creating monitors changes desktop layout and is unnecessary for observing a target window.

- Archived the workspace (97240f7) and public implementation (717c75f) on local feat/virtual-display and feat/virtual-display-main.
- Removed AgentDisplay, its Objective-C shim, opt-in configuration, placement hints, test monitor creation and JS guidance. The dispatcher and JS accept legacy keep as a no-op and reject moves and restoration. Existing window capture and occlusion handling remain.
- Swift reported 520 tests including 12 skips and zero failures. Node passed 51 tests. The signed Dev build verified successfully. With the old environment switch enabled, proxied MCP tools/list omitted placement and direct CLI dispatch rejected agent_display.
- Proxied CLI execution reported peerUnavailable and pipe failures before reaching the intended rejection. The cause is unconfirmed. No physical layout changes, live shield tests or chat UI implementation.
- Removed obsolete parking benchmarks from the active reproducibility guide and reference index.
