# Windows MCP prewarming

- [x] Bring #205 onto the window-targeting implementation in main.
- [x] Own the spare process within the MCP transport lifetime and keep CLI
  calls on the existing one-shot path.
- [ ] Verify real Windows calls and cleanup on EOF, and simulate a failed
  pipe write after sending part of an action.
