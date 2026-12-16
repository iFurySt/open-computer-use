param([Parameter(Mandatory = $true)][string]$RuntimePath)
$ErrorActionPreference = "Stop"
# The runtime's production dispatch (its top-level try/catch) with stubbed actions and observation. Runs under pwsh
# on any OS.
$tokens = $null; $errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($RuntimePath, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
$dispatch = @($ast.EndBlock.Statements | Where-Object { $_ -is [System.Management.Automation.Language.TryStatementAst] -and $_.Body.Extent.Text -match '\$operation\.tool' })
if ($dispatch.Count -ne 1) { throw "Production dispatch missing" }
$windowResolver = $ast.Find({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Resolve-OperationWindow' }, $true)
Invoke-Expression $windowResolver.Extent.Text
Add-Type @'
public static class OCUWin32 {
    public static bool Hung;
    public static int TargetLevel = 8192;
    public static int IntegrityLevel(uint pid) { return pid == 42 ? TargetLevel : 8192; }
    public static bool IsHung(System.IntPtr hwnd, uint timeout) { return Hung; }
    public static bool IsAlive(System.IntPtr hwnd) { return hwnd.ToInt64() != 99; }
    public static uint OwnerProcessOf(System.IntPtr hwnd) { return hwnd.ToInt64() == 43 ? 43U : 42U; }
}
'@

function Assert($condition, $message) { if (-not $condition) { throw $message } }
function Start-Sleep { param($Milliseconds) }
function Resolve-App($query) { [pscustomobject]@{ Id = 42; ProcessName = "fixture"; MainWindowHandle = [IntPtr]42 } }
function Resolve-WindowById($query, $handle) { [pscustomobject]@{ Id = 42; ProcessName = "fixture"; MainWindowHandle = [IntPtr]$handle } }
$HangProbeTimeoutMs = 1000
foreach ($guard in $ast.FindAll({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -in @('Assert-WindowResponds', 'Assert-InputAllowed', 'Resolve-ModalWindow', 'Test-PopupOwner') }, $true)) {
    Invoke-Expression $guard.Extent.Text
}
function Find-Element($process, $record) { $null }
function Invoke-Operation($process, $operation, $element) { $script:target = $script:TargetHwnd; Send-Key $script:target $operation.key $operation.key_method }
function Send-Key($hwnd, $key, $method) { $script:sent++; if ($key -eq "broken") { throw "PostMessage key delivery failed." } }
function Resolve-ObservationOptions($operation) { [pscustomobject]@{ include_ax = $true; include_screenshot = $true } }
function Resolve-TextLimit($value) { 500 }
function Build-Snapshot { if ($script:windowClosed) { throw 'appNotFound("fixture")' }; [pscustomobject]@{ app = [pscustomobject]@{ pid = 42 } } }
function Dispatch($operation) {
    $script:sent = 0
    $script:TargetHwnd = $null
    $response = $null
    Invoke-Expression $dispatch[0].Extent.Text
    return $response
}

$script:windowClosed = $true
$r = Dispatch ([pscustomobject]@{ tool = "press_key"; app = "fixture"; key = "Return" })
Assert ($r.ok -and $script:sent -eq 1 -and $r.observationError -match "appNotFound") "A delivered key whose window then closed was reported as failed: $($r | ConvertTo-Json -Compress)"
Assert ($null -eq $r.snapshot) "A snapshot was returned for a window that could not be read"
$r = Dispatch ([pscustomobject]@{ tool = "get_app_state"; app = "fixture" })
Assert (-not $r.ok -and $r.error -match "appNotFound") "A failed get_app_state was not an error"
$script:windowClosed = $false
$r = Dispatch ([pscustomobject]@{ tool = "press_key"; app = "fixture"; key = "Return" })
Assert ($r.ok -and $r.snapshot.app.pid -eq 42 -and $null -eq $r.observationError) "A delivered key lost its snapshot"
$r = Dispatch ([pscustomobject]@{ tool = "press_key"; app = "fixture"; key = "broken" })
Assert (-not $r.ok -and $r.error -match "delivery failed" -and $null -eq $r.observationError) "A failed action was not an error"
foreach ($identity in @(@{ expected_pid = 43; windowHandle = 42 }, @{ expected_pid = 42; windowHandle = 43 }, @{ expected_pid = 42; windowHandle = 99 })) {
    $r = Dispatch ([pscustomobject](@{ tool = 'press_key'; app = 'fixture'; key = 'Return' } + $identity))
    Assert (-not $r.ok -and $r.error -match 'staleSnapshot' -and $script:sent -eq 0) 'Input was sent after an application restart, window closure or window reassignment'
}
$r = Dispatch ([pscustomobject]@{ tool = 'press_key'; app = 'fixture'; key = 'Return'; expected_pid = 42; windowHandle = 44 })
Assert ($r.ok -and $script:sent -eq 1 -and [long]$script:target -eq 44) 'Input did not retain the observed window when MainWindowHandle changed'
Write-Output "Action dispatch: delivered action with a failed observation, failed observation alone, observed action and failed action passed."

$command = [pscustomobject]@{ tool = 'press_key'; app = 'fixture'; key = 'Return' }
[OCUWin32]::Hung = $true
$r = Dispatch $command
Assert (-not $r.ok -and $r.error -match 'not responding' -and $script:sent -eq 0) 'Hung window received input'
[OCUWin32]::Hung = $false
foreach ($level in @(-1, 12288)) {
    [OCUWin32]::TargetLevel = $level
    $r = Dispatch $command
    Assert (-not $r.ok -and $r.error -match 'integrity' -and $script:sent -eq 0) 'Unverified or elevated process received input'
}
[OCUWin32]::TargetLevel = 8192
function Get-AppWindows([switch]$IncludeOwned) { $script:dialogs }
$owner = [pscustomobject]@{ Id = 42; MainWindowHandle = 42; Enabled = $false }
$dialog = [pscustomobject]@{ Id = 43; Owner = 42; MainWindowHandle = 84; Enabled = $true; WindowClass = '#32770' }
$script:dialogs = @($dialog)
$resolved = Resolve-ModalWindow $owner
Assert ($resolved.Id -eq 43 -and $resolved.ModalOwner.Id -eq 42) 'Owned file dialog missing'
$script:dialogs += [pscustomobject]@{ Id = 44; Owner = 42; MainWindowHandle = 85; Enabled = $true; WindowClass = '#32770' }
Assert ((Resolve-ModalWindow $owner).Id -eq 42) 'Ambiguous dialog was selected'
$popup = [pscustomobject]@{ Id = 43; Owner = 84 }
Assert (Test-PopupOwner $popup 42 @{84 = $dialog}) 'Popup owner chain lost'
$popup.Id = 44
Assert (-not (Test-PopupOwner $popup 42 @{84 = $dialog})) 'Popup crossed process boundary'
Write-Output 'Window dispatch guards, unique modal dialog and popup ownership passed (modeled Win32).'
