# Linux runtime reads AT-SPI natively in Go

The Linux runtime wrote an embedded `runtime.py` to a temporary file and ran `python3` for every tool call; the
Python bridge reached AT-SPI2 through PyGObject. Each call paid an interpreter start, a fresh accessibility-bus
connection and one D-Bus round trip per node property, and a screenshot was a crop of the root window, so a covered
window returned whatever covered it. `docs/QUALITY_SCORE.md` already named a more native Go D-Bus bridge as the next
step.

The runtime now talks to AT-SPI2 in process over D-Bus (`godbus/dbus`) and to X11 through `jezek/xgb`. The MCP
server, the `call` / `snapshot` / `doctor` CLI, the nine tool schemas and the `get_app_state` text are unchanged;
`runLinuxRequest` replaces the Python bridge behind them. What changes underneath:

- Reads: a level's children are read in parallel (32 requests in flight); `get_app_state` reads the window once and
  keeps the budget's nodes by the same ranks as before (controls, other nodes, collections, hidden), printed in tree
  order. A huge table lists the cells of its visible block. Subtrees that are neither showing nor placed (closed
  menus, unrealised stack pages) are not read at all; nodes a toolkit parks at its off-screen mark stay, marked
  `(offscreen)`. Lines name `checked`, `selected`, `expanded` / `collapsed`, `pressed`, `offscreen` and `disabled`,
  and GTK 4's widget-plumbing action names are left out of `Secondary Actions`.
- Failures: D-Bus errors are graded in one place, so a read that failed is not taken for absence, an app that stops
  answering is probed once and named, and a write the app left unanswered is reported as possibly applied instead of
  being sent again another way.
- Writes: text goes in through EditableText and is read back; keys follow only when the toolkit provably declined the
  write. `set_value` refuses read-only and disabled fields before writing and verifies the value it set.
- Input: keys and pointer input go out only once the target window is proven to hold the keyboard or to be on top
  under the point; a modal dialog that blocks an element is refused. Without a window manager (a bare Xvfb) the X
  input focus is the active window.
- After an action, read-back waits for the app's own change event (up to 500 ms) instead of a fixed 120 ms sleep.
- Pictures: on X11 the window's own pixels (through Composite when it is covered); on GNOME Wayland the Screenshot
  portal, cropped where GNOME Shell proves the window's place.
- `doctor` checks the accessibility bus, the registered apps, the X display or the portal, and says what to fix.

The Linux smokes drive the native binary only: the hidden-details check follows the new reading of unshown nodes,
the password smoke reads GTK 3 and GTK 4 fixtures through `call get_app_state`, and `scripts/ci.sh` no longer runs
`runtime_test.py`. The front-end tests use a JSON fake of the runtime instead of a fake `python3`.

Verified on a throwaway Ubuntu 24.04 VM (Xvfb, no window manager): all eight Linux smokes pass with the new binary
(read-back, focus, hidden, observation, set_value, tree budget, Qt read-only, password), and the session-discovery
smoke's native checks pass against the pre-#184 baseline. On `gtk3-widget-factory`, median of five warm runs: tree-only
`get_app_state` 403 to 426 ms against 600 to 815 ms, with picture 495 to 508 ms against 669 to 730 ms, `list_apps` 25 to
29 ms against 156 to 158 ms (the spread is across separate runs of the five). The new tree printed 158 lines against
260, because unshown subtrees are no longer read. Not covered by this run: GNOME Wayland (portal input and capture)
and a covered window's picture.
