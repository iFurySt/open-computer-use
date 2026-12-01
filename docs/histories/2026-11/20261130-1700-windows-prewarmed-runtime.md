# Windows runtime starts ahead of the call

Every Windows tool call started `powershell.exe`, which then compiled the
runtime's C# types before doing any work. That cost about a second per call:
`list_apps` took about 0.5 s and `get_app_state` about 0.9 s on a quiet
Windows 11 desktop, most of it startup.

The runtime now has a `-Serve` mode. It starts, compiles its types, prints a
ready line and waits for operations on stdin, one JSON object per line, and
answers each with a single line prefixed with the record separator and `OCU `.
Serve mode runs the same dispatch block as a one-shot call, found in the
script's own syntax tree, so both paths share one implementation and the
existing tests keep covering it.

The MCP server keeps one prewarmed runtime process. A call takes it, sends
its operation and lets it exit, and a replacement starts in the background.
Each process still answers exactly one operation. A long-lived runtime was
faster still (about 0.2 s for `get_app_state`), but UI Automation caches each
window's provider for the life of the client process: in testing, a WinForms
window once came back as a bare pane instead of its Edit and Document controls,
and every later call in that process saw the same panes, so a background
`type_text` that must be refused was posted to the window. A fresh process per
operation keeps today's behaviour.

- If the prewarmed process cannot start, or died while idle, the call uses the
  one-shot runtime; the request was never delivered.
- If it dies or times out after receiving an action, the action is reported as
  possibly delivered, as before; read-only calls fall back to one-shot.
- Requests are sent as ASCII with non-ASCII text escaped, so console code
  pages cannot change typed text.
- `OPEN_COMPUTER_USE_WINDOWS_ONESHOT_RUNTIME=1` restores a process per call.

With 1.5 s between calls, as when a model thinks between actions, `list_apps`
went from about 500 ms to 190 ms and `get_app_state` from about 900 ms to
500 ms. Calls sent back to back can wait for the next process to finish
starting. Go tests cover the request encoding, the fallback when the runtime
cannot start, fresh processes per call, a prewarmed call's latency, non-ASCII
text through stdin, and the fallback after an idle process dies.

Key files: `apps/OpenComputerUseWindows/prewarmed_bridge.go`,
`apps/OpenComputerUseWindows/runtime.ps1`, `apps/OpenComputerUseWindows/main.go`.

### Maintainer review

Synced with the window-selection changes. Each MCP session owns its spare
process and waits for cleanup at shutdown. CLI calls use the one-shot
runtime. A write or response error after attempting an action preserves
the existing uncertain-delivery result. The 30-second limit covers both
request writes and response reads. Read-only `list_windows` can use the
same safe retry path as other observations.
