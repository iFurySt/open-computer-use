# Windows posted drag reaches the child window

#91 reported that posted mouse input went to the top-level window, not the
child window under the point. The 2026-11-03 change fixed posted clicks and #169
fixed posted keys, but posted `drag` still sent every message to the top-level
HWND in top-level client coordinates and discarded each `PostMessage` result.
In apps whose content is a child window (the issue names WinForms, Notepad and
Explorer), a drag returned success and nothing happened.

A posted drag now uses the same `ClickTarget` walk as a posted click: it checks
the window geometry, resolves the deepest enabled child under the start point,
and sends the move, button-down, 12 moves and button-up to that child in its
client coordinates. That is where a real drag goes too, because the window that
gets the button-down holds the mouse capture. A failed `PostMessage` is
reported, and the button-up is still sent once the button-down was attempted.
The global pointer path is unchanged.

The WinForms target fixture counts a press, move and release on its nested
panel. `windows-target-smoke.ps1` drags across that panel through MCP. With the
fix the panel records one drag. The CI baseline step runs the same script
against v1.1.4 and expects none, which reproduces the original defect.
`windows-target.test.ps1` runs the production `Send-Drag` with Win32 doubles to
check child routing, local coordinates, stale geometry and each delivery
failure, including the release after a failed button-down.
