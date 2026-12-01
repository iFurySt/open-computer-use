# Windows input tools: chords, text selection, hover, batches and screen capture

More gaps against Codex and Claude computer use on Windows, closed without
moving the real pointer or keyboard by default.

**Key chords.** Window messages cannot hold Ctrl down, so `press_key` refused
every combination unless global input was enabled. It now carries out
`ctrl+a`, `ctrl+c`, `ctrl+x`, `ctrl+v` and `ctrl+z` as the editing commands
they stand for. In a focused Edit or RichEdit control that is `EM_SETSEL`,
`WM_COPY`, `WM_CUT`, `WM_PASTE` and `WM_UNDO`. Where no child window has focus
(WPF, and other UI Automation-only surfaces; only WPF was exercised), `ctrl+a`
and `ctrl+c` use UI Automation's text pattern and
`ctrl+v` types the clipboard text. Checks that can fail (nothing selected,
read-only field, empty clipboard, nothing to undo) run before anything is sent.
Once a command is sent, a failed read-back is reported as a note, never as an
error, so it is not repeated. Other chords are still refused.

**What an action did.** Action results can now lead with a note from the
runtime saying what was actually done ("ctrl+a: selected all 12 characters in
the focused Edit field (EM_SETSEL)"). The note is kept when the follow-up
observation fails.

**select_text.** Selects the first exact match, or all text, inside one text
element without moving keyboard focus. It uses `EM_SETSEL` in an Edit/RichEdit
(RichEdit offsets count a line break as one character), otherwise the text
pattern. The selection is read back.

**hover.** Moves over an element or screenshot point to reveal tooltips and
hover menus. By default it posts `WM_MOUSEMOVE` twice and then the
`WM_MOUSEHOVER` that `TrackMouseEvent` would produce. With global fallbacks
enabled it moves the real pointer.

**Posted mouse input.** Every posted click, scroll, drag and hover result names
the window class that received it. It warns for surfaces that often ignore
posted mouse input (Chromium render windows, CoreWindow, Unity, SDL, GLFW,
Firefox). WPF reads the real pointer and ignores posted clicks, which used to
report success. A coordinate click that would fall back to posted messages in
a WPF window is now refused before sending. An explicit `app_post` still
sends, with a warning.

**perform_actions.** Runs up to 20 steps in one call: click, hover, type_text,
press_key, set_value, select_text, scroll, drag, perform_secondary_action and
wait. Element indexes and screenshot coordinates in every step refer to the
observation made before the call, and only the last step observes the window
again. All steps are validated before any runs, and the first failure stops
the batch and says which steps were delivered.

**screenshot and zoom.** `screenshot` captures all monitors or one, numbered
like the taskbars, scaled so the long side is at most 1600 px. The text gives
the monitor layout and scale. `zoom` captures part of the last screenshot
again at full resolution and enlarges small areas. Terminals, password
managers, Windows Security and sign-in prompts are painted over where they
show. Consoles are matched by window class as well as process, since they can
report the shell's pid. The z-order is walked from the top so windows in front
of them stay visible, and layered or click-through windows never count as
covering. The images are for looking only; actions still take `get_app_state`
coordinates. `OPEN_COMPUTER_USE_DISABLE_SCREEN_CAPTURE=1` turns both off.

Checked on this machine:

- `windows-text-smoke.ps1` (new WPF text fixture): select_text, UI Automation
  `ctrl+a`/`ctrl+c`, a refused `ctrl+x`, a batch and a failing batch, and a
  refused posted click to WPF. The clipboard is restored afterwards.
- `windows-keyboard-focus-smoke.ps1` (WinForms) adds the edit-control chords,
  select_text with typing over the selection, and a posted hover. The
  fixture's earlier steps are flaky here before and after the change.
- `windows-screen.test.ps1` checks which windows are blacked out and that
  windows in front stay visible, by pixel color over Win32 doubles.
- A live capture of three monitors and a zoom into the taskbar clock were read
  back. A real console was not opened for the blackout check, since a visible
  console can take focus from the person using the machine.
- Go tests cover notes, select_text, hover, batches, screenshot and zoom.

Key files: `apps/OpenComputerUseWindows/runtime.ps1`,
`apps/OpenComputerUseWindows/main.go`, `apps/OpenComputerUseWindows/batch.go`,
`apps/OpenComputerUseWindows/screen.go`,
`scripts/tests/windows-text-smoke.ps1`,
`scripts/tests/fixtures/WindowsTextFixture.ps1`,
`scripts/tests/windows-screen.test.ps1`.
