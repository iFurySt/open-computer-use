# Windows helper window pick

An app named by pid took its topmost visible window, which for a Tauri/WebView2
app can be a 16x16 singleton helper; a name took the same helper whenever no
window was capturable (the main one minimized or off-screen). A pid now goes
through the same capturable-first choice as a name, also when all of the app's
windows are owned, and without a capturable window a minimized or full-size
window comes before one smaller than a screenshot allows.

`windows-app-resolution.test.ps1` covers a pid and a name with a 16x16 helper
above the main window, captured, minimized and owned. A live off-screen
WinForms fixture with a 16x16 helper resolves to its main window by pid, and an
element click on its button runs through UI Automation Invoke with the
foreground window unchanged.
