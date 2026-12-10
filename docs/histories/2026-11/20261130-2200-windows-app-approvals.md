# Windows per-app approvals

Codex and Claude computer use ask before an agent first uses an app. The
Windows runtime would observe and control any app an agent named.

Changes:

- The first `get_app_state` of an app asks the user, through an MCP elicitation
  form, to allow it for this session, always, or deny it. The prompt names the
  window title and process. The choice is a single enum string; some clients
  render booleans as checkboxes.
- "Always" is kept one process name per line in
  `%APPDATA%\open-computer-use\approved-apps.txt` (or
  `OPEN_COMPUTER_USE_APPROVALS_FILE`). The same file is how clients that cannot
  show prompts, and the `call`/`snapshot` CLI commands, get access. Their
  refusal names the file and the line to add.
- The gate runs inside the observation, before anything is cached or returned,
  so a refused app leaves no snapshot and actions on it fail. Approvals are
  keyed on the resolved process, not on the name the caller used.
- A denial holds for the session. A dismissed or unanswered prompt is "not
  now" and asks again next time.
- The transport routes the client's answer to a request the server sent while
  a tool call runs. The wait ends on cancellation of that call, on disconnect,
  or after 100 s, under Codex's default 120 s tool timeout. A late answer is
  dropped.
- `initialize` echoes protocol `2025-06-18` and `2025-11-25`, which prompts
  need; other versions still get `2025-03-26`. Claude Code 2.1 asks for
  `2025-11-25` with form and url elicitation. Codex and OpenCode builds
  contain elicitation support too.
- Terminals, password managers, Windows Security and sign-in prompts are
  refused by the runtime before any read or input, for every tool and both
  entry points. This uses the same window class and process rules that black
  them out of screen captures. PowerShell-hosted GUI windows such as the test
  fixtures are not terminals and stay allowed.
- `OPEN_COMPUTER_USE_APP_APPROVALS=off` turns the prompts off. The Windows CI
  job sets it, since its scripted clients cannot answer prompts.
  `windows-approval-smoke.ps1` turns them back on.

Checked with `windows-approval-smoke.ps1`, acting as a client that shows
prompts:

- A denial names the app, returns nothing and holds without asking again.
- "Always" observes the app and writes the file.
- A client without prompts is allowed through the file, and is otherwise told
  how to approve.

Go tests cover each decision, the file, capability and version negotiation,
and a prompt over the real transport, including cancellation while the prompt
is open. `windows-screen.test.ps1` covers the runtime refusal.

Key files: `apps/OpenComputerUseWindows/approvals.go`,
`apps/OpenComputerUseWindows/mcp_transport.go`,
`apps/OpenComputerUseWindows/main.go`,
`apps/OpenComputerUseWindows/runtime.ps1`,
`scripts/tests/windows-approval-smoke.ps1`.
