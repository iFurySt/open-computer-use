# Windows cross-process file dialog

- [x] Extract the standard owned file dialog from PR #209.
- [x] Bind the observed dialog and recheck the window identity and integrity
  at delivery.
- [x] Compare the old and new Windows runtime using the real two-process
  file chooser fixture.

The [Windows desktop job](https://github.com/iFurySt/open-computer-use/actions/runs/46608694063)
verified that the old runtime observed the disabled owner. The fixed runtime
bound the dialog, typed the path into the native edit, clicked Open, and
verified the selected file and the re-enabled owner.
