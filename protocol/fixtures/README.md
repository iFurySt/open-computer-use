# Native desktop fixtures

These small counter windows let the public SDK prove an actual semantic action,
capture, identity checks and independent session cleanup. They do not use the
user's applications or external services. Build the SDK before running Node tests;
`sdk:test` rebuilds its output and must not run concurrently with native tests.

## Windows and Linux window checks

Build the SDK, set `COMPUTER_USE_RUNTIME_PATH` to the matching executable,
then run `node protocol/fixtures/device-test.mjs` on a logged-in desktop with
Node 24. Windows needs Windows PowerShell and WinForms. Linux needs Python 3
with PyGObject, GTK 3 and AT-SPI. The script starts two test windows and two
private clients. It checks selection, AX deltas, semantic delivery, peer
invalidation and closed-window rejection, then closes its own fixture.
It prints the input-gap capability and checks configuration when available.
Add `--input-gap` on Windows or X11 and follow the mouse movement prompts
to check busy and idle admission on an activation-enabled observation.
This test does not check screen capture or keyboard delivery.

## Windows (interactive desktop)

With Node 24 and Go 1.23.4 or later installed, run Windows PowerShell (`powershell.exe`) from the repository root in a logged-in desktop session:

```powershell
npm ci --ignore-scripts
npm run sdk:test
New-Item -ItemType Directory -Force dist/native | Out-Null
go -C packages/runtime-go test ./...
go -C apps/OpenComputerUseWindows test ./...
go -C apps/OpenComputerUseWindows build -trimpath -o ../../dist/native/open-computer-use.exe .
$env:COMPUTER_USE_RUNTIME_PATH = Join-Path $PWD 'dist/native/open-computer-use.exe'
node --test protocol/native.test.mjs
```

Stop if any command fails. Go builds for the current Windows architecture. Then run the real desktop test:

```powershell
$ErrorActionPreference = 'Stop'
$fixtureDirectory = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([Guid]::NewGuid().ToString()))
$fixture = Join-Path $fixtureDirectory.FullName 'CherrySDKFixture.exe'
& ./protocol/fixtures/windows.ps1 -OutputPath $fixture
$process = Start-Process $fixture -PassThru
try {
  $env:COMPUTER_USE_RUNTIME_PATH = Join-Path $PWD 'dist/native/open-computer-use.exe'
  $env:COMPUTER_USE_FIXTURE_APP = 'CherrySDKFixture'
  $env:COMPUTER_USE_REQUIRE_SCREENSHOT = '1'
  node --test protocol/desktop.test.mjs
  if ($LASTEXITCODE -ne 0) { throw 'Desktop contract failed' }
} finally {
  Stop-Process -Id $process.Id -ErrorAction SilentlyContinue
  Remove-Item -LiteralPath $fixtureDirectory.FullName -Recurse -Force
}
```

Adjust the runtime path to the build output. The fixture uses WinForms; its real
InvokePattern also guards against default UIA providers failing to initialize from
PowerShell dynamic frames. `go test ./...` in `apps/OpenComputerUseWindows` tests
worker and descendant exit after read cancellation and forced Go-owner death.

Parallels users can run these commands with `prlctl exec <vm> --current-user` so
the fixture and runtime share the logged-in user's interactive session. Session 0
is not a valid replacement for a GUI test. Portable Node and a cross-built Go
executable suffice; no Go installation is needed inside the VM.

### Windows full-action regression

Build `windows-actions.ps1` into `CherrySDKActions.exe`, start that fixture in the
same interactive session, and run `node --test protocol/windows-desktop.test.mjs`
with `COMPUTER_USE_WINDOWS_ACTION_FIXTURE=CherrySDKActions` and the runtime path set.
Stop the fixture in `finally`, as with the counter above. The test verifies Chinese
UIA targets and all seven SDK actions. The key, wheel and drag assertions inspect
messages received by the fixture window; they do not imply that arbitrary apps
accept the same background messages.

## Linux X11

Follow the [Python-free Docker instructions](../../experiments/LinuxNativeProbe/README.md).
That runner builds a GTK fixture and executes both native lifecycle and desktop
tests before the standalone probe. SDK capture discovers the window by PID/title;
it does not receive the probe's fixture window ID. Wayland capture works on Sway and
Hyprland only; `testdata/wlroots-session.sh` runs the capture and pointer tests in an
isolated headless Sway, and in a nested Hyprland
(`OCU_HYPRLAND_PARENT=wayland-0` nests it as a window in the current desktop; test
input stays on the nested seat, so leave that window alone while the tests run).

### Linux semantic actions (signed-in desktop)

`apps/OpenComputerUseLinux/testdata/gtk_fixture.py` needs python3 with GTK 3; the
runtime under test is Python-free. Global input tests must run inside
`apps/OpenComputerUseLinux/testdata/x11-session.sh`, an isolated Xephyr or Xvfb
session, so that keys and pointer motion never reach a desktop in use; CI runs them
under Xvfb. On a real Wayland desktop, `linux-desktop.test.mjs` checks the refusals
before any grant and never opens the portal dialog. Inside
`apps/OpenComputerUseLinux/testdata/gnome-session.sh` (a headless GNOME Shell with
private runtime and config directories; set `OPEN_COMPUTER_USE_WAYLAND_HELPER` to a
built helper) the same test also grants `remoteDesktop` through Mutter's API and sends
keys. The Go test `TestGNOMEWaylandKeyboard` runs there too. CI runs both in a separate
`ubuntu-26.04` job (GNOME 50): on `ubuntu-24.04` (GNOME 46) the shell focuses the headless
fixture but GTK never reports it active, so keys are correctly refused there. Session services may mount FUSE filesystems in the
private runtime directory; the scripts unmount them on exit and never let cleanup change
the command's exit status.

`apps/OpenComputerUseLinux/testdata/wlroots-session.sh sway|hyprland <command>` provides
the same isolation for headless Sway, or Hyprland nested in a headless labwc (needs a
GPU render node). It loads only its own compositor configuration and stops every
process that carries the session's private root, including compositors that re-exec
away from their parent. Start the fixture, then run
`node --test protocol/linux-desktop.test.mjs` with
`COMPUTER_USE_LINUX_ACTION_FIXTURE=cherry-linux-fixture` and the runtime path set,
or `OPEN_COMPUTER_USE_LINUX_DESKTOP_TEST=1 go test ./internal/desktop/` in
`apps/OpenComputerUseLinux` (which starts the fixture itself). Typing assertions
need the fixture window to keep focus. The fixture briefly takes focus.

## macOS (manual permissions)

Build the complete development app with a stable certificate signing identity, and explicitly grant that app
Accessibility and Screen Recording in System Settings. Queries do not prompt or
grant permission. From the repository root, with the SDK already built:

```sh
swiftc protocol/fixtures/macos.swift -o /tmp/CherrySDKFixture
/tmp/CherrySDKFixture &
fixture_pid=$!
trap 'kill "$fixture_pid" 2>/dev/null || true' EXIT
COMPUTER_USE_RUNTIME_PATH="$PWD/dist/Cherry Computer Use (Dev).app" \
COMPUTER_USE_FIXTURE_APP=CherrySDKFixture COMPUTER_USE_REQUIRE_SCREENSHOT=1 \
node --test protocol/desktop.test.mjs
```

Avoid forcing ad-hoc signing during repeated local permission validation; use the
build script’s `identity` mode and a fixed available signing identity.

The fixture has compiled locally; the SDK GUI test remains pending OS grants.
The macOS CI job checks lifecycle and Swift contracts only and does not claim a
permission-granted desktop test.
