# Window targeting on macOS and Windows

- [x] Integrate #124 with current main, including the display note from #112.
- [x] Keep explicitly observed windows bound to their actions and reject input
  that would go to another window. Check CLI, MCP, and JavaScript.
- [x] Validate macOS on a disposable two-window AppKit receiver and run repository tests.
- [x] Review #206's independent window and popup changes after #204. Keep
  transport prewarming from #205 out of this change.
- [x] Align the macOS and Windows `list_windows` data and JS entry point.
  Verify a second window and owned popup through native Windows MCP.
