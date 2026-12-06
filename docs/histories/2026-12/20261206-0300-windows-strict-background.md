# Windows strict background

Port of the opt-in strict background switch from the macOS PR #228 to the
Windows runtime. `OPEN_COMPUTER_USE_STRICT_BACKGROUND=1` overrides
`OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS`,
`OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH` and
`OPEN_COMPUTER_USE_WINDOWS_ALLOW_FOCUS_ACTIONS`: global clicks and keys,
real-pointer scroll and drag, app launch and SetFocus are refused before
anything is sent, naming the switch.

Beyond #228: every action compares the foreground window before and after.
When the target app took the foreground during the action (a dialog it opened
in response), the result carries a notice, so a host learns about focus it
could not prevent.

Go and PowerShell unit tests cover the refusals with the other switches on;
the dispatch test doubles stub the foreground read.
