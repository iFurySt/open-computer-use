# Windows owned file dialog

Extract the file-dialog fix from #209. A disabled owner can observe and bind
one standard dialog in another process when the owner HWND matches. Resolve
the same relationship before input and preserve both integrity checks. Use
the existing focused typing and screenshot-coordinate click paths for shell controls.

The Windows smoke uses the author's two-process file dialog fixture. It
compares main before the fix with this build, types the temporary file path,
and verifies the real dialog's returned path. The earlier batch, approval,
screen capture and return-state changes are outside this patch.
