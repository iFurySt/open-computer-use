# Windows MCP prewarming

- [x] Bring #205 onto the window-targeting implementation in main.
- [x] Own the spare process within the MCP transport lifetime and keep CLI
  calls on the existing one-shot path.
- [x] Verify real Windows calls and cleanup on EOF, and simulate a failed
  pipe write after sending part of an action.

The [Windows desktop job](https://github.com/iFurySt/open-computer-use/actions/runs/46604291919)
passed the real runtime and EOF cleanup checks. The Go test simulates a partial
pipe write and verifies the bridge reports uncertain delivery without replaying
the action.
