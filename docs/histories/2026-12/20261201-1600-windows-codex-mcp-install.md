# Install Codex MCP on Windows

Issue #23 reports that the POSIX installers fail on Windows. The npm launcher
explicitly refused `install-codex-mcp` in its Windows path. It now invokes the
packaged Node config helper using the running Node executable and the Codex
home configured by the caller. Plugin installation is a separate path.

The regression reproduced the former refusal. It runs the real config helper
with a temporary home containing spaces, checks preservation of an existing
server, and compares bytes after a second install. Windows CI runs the same
test with the native Windows Node binary.
