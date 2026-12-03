# Windows approval prompts in hosts that fill the form themselves

T3 Code cancelled every open-computer-use approval prompt without showing
it. Its Claude adapter does not render the form: it shows Approve / Decline /
Always allow this session / Cancel, and on Approve fills each enum field with
the value that reads as plain approval (`allow`, `accept`, `approve`, `once`,
optionally followed by "once" or "this time", and without "session" or
"always"). Defaults are stripped first. Our values were `session`, `always`
and `deny`, so the required field stayed empty and T3 cancelled the prompt
before drawing the card (its server trace logs "Cancelled an MCP elicitation
the approval card cannot answer.").

Changes:

- The session choice is now the value `allow`; `always` and `deny` are
  unchanged, and the labels are the same.
- An elicitation answered with `decline` is a denial for the session, as the
  MCP spec means it. `cancel` still counts as dismissed and asks again.
- Unit tests cover the `allow` value and a declined prompt;
  `windows-approval-smoke.ps1` checks the prompt offers `allow`.
