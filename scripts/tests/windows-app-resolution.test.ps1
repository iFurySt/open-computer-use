param([Parameter(Mandatory = $true)][string]$RuntimePath)
$ErrorActionPreference = "Stop"
# Production app/window resolution over a Win32 window-list double. Runs under pwsh on any OS; real UWP frames and
# modal dialogs are a desktop test.
$tokens = $null; $errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($RuntimePath, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
$names = @("Resolve-App", "Resolve-ModalWindow", "Get-AppWindows", "List-Apps", "Test-EnvFlagEnabled", "Test-TaskbarClass", "Select-UsableWindow", "Select-AppWindow", "Select-OrdinaryWindow", "Test-GlobalPointerFallbackEnabled", "Get-TaskbarWindows", "Resolve-WindowById", "Test-PopupWindow", "Test-PopupOwner", "Get-PopupWindows", "List-Windows")
$functions = $ast.FindAll({ param($node) $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -in $names }, $true)
if ($functions.Count -ne $names.Count) { throw "Production resolution functions missing: $($names | Where-Object { $_ -notin @($functions | ForEach-Object Name) })" }
foreach ($function in $functions) { Invoke-Expression $function.Extent.Text }
Add-Type -TypeDefinition @"
using System;
using System.Collections.Generic;
public static class OCUWin32 {
 public class TopWindow { public IntPtr Handle, Owner, ContentHandle; public uint ProcessId, HostProcessId; public bool Enabled, Hosted; public string Title, ClassName; public uint Style, ExStyle; }
 public static List<TopWindow> windows = new List<TopWindow>();
 public static List<TopWindow> TopLevelWindows() { return windows; }
 public static void Add(long handle, uint processId, string title, long owner, bool enabled) { Add(handle, processId, title, owner, enabled, ""); }
 public static void Add(long handle, uint processId, string title, long owner, bool enabled, string className) { Add(handle, processId, title, owner, enabled, className, 0, 0); }
 public static void Add(long handle, uint processId, string title, long owner, bool enabled, string className, uint style, uint exStyle) {
  TopWindow w = new TopWindow(); w.Handle = (IntPtr)handle; w.ProcessId = processId; w.Title = title; w.Owner = (IntPtr)owner; w.Enabled = enabled; w.ClassName = className; w.Style = style; w.ExStyle = exStyle;
  windows.Add(w);
 }
}
"@
function Assert($condition, $message) { if (-not $condition) { throw $message } }
# A window below 24 px a side is a helper; frames are only consulted when nothing is capturable.
$script:degenerate = @{}
function Test-DegenerateWindow($hwnd) { [bool]$script:degenerate[[int][int64]$hwnd] }
# Process.MainWindowHandle as Windows reports it: ApplicationFrameHost owns every UWP frame and names one of them;
# the UWP apps themselves have none.
function Get-Process {
    @([pscustomobject]@{ Id = 500; ProcessName = "chrome"; MainWindowHandle = [IntPtr]80; MainWindowTitle = "notepad tips - Google Chrome" },
      [pscustomobject]@{ Id = 600; ProcessName = "ApplicationFrameHost"; MainWindowHandle = [IntPtr]90; MainWindowTitle = "Calculator" },
      [pscustomobject]@{ Id = 300; ProcessName = "CalculatorApp"; MainWindowHandle = [IntPtr]::Zero; MainWindowTitle = "" },
      [pscustomobject]@{ Id = 700; ProcessName = "SystemSettings"; MainWindowHandle = [IntPtr]::Zero; MainWindowTitle = "" },
      [pscustomobject]@{ Id = 400; ProcessName = "notepad"; MainWindowHandle = [IntPtr]200; MainWindowTitle = "a.txt - Notepad" })
}
function Get-CapturableWindowFrame($hwnd) { [pscustomobject]@{ x = 0; y = 0; width = 400; height = 300 } }
# z-order, topmost first. A browser tab's title mentions notepad. Frames 90 and 95 host the CoreWindows of pids 300 and 700. Notepad's window 200 is disabled
# by the modal dialog 201 it owns.
[OCUWin32]::Add(80, 500, "notepad tips - Google Chrome", 0, $true)
[OCUWin32]::Add(90, 300, "Calculator", 0, $true)
[OCUWin32]::Add(95, 700, "Settings", 0, $true)
[OCUWin32]::Add(201, 400, "Notepad", 200, $true)
[OCUWin32]::Add(200, 400, "a.txt - Notepad", 0, $false)
function Resolve($query) { try { Resolve-App $query } catch { $_.Exception.Message } }

$calc = Resolve "CalculatorApp.exe"
Assert ($calc.Id -eq 300 -and $calc.MainWindowHandle -eq [IntPtr]90) "A UWP app was not found by its own process name: $calc"
$settings = Resolve "Settings"
Assert ($settings.Id -eq 700 -and $settings.MainWindowHandle -eq [IntPtr]95) "A second UWP app was not found by its title: $settings"
Assert ((Resolve "Calculator").Id -eq 300) "A UWP title resolved to ApplicationFrameHost"
foreach ($query in @("notepad", "400", "a.txt")) {
    $notepad = Resolve $query
    Assert ($notepad.Id -eq 400 -and $notepad.MainWindowHandle -eq [IntPtr]201 -and $notepad.MainWindowTitle -eq "Notepad") "'$query' did not resolve to the modal dialog blocking Notepad: $($notepad | ConvertTo-Json -Compress)"
}
@([OCUWin32]::windows | Where-Object { $_.Handle -eq [IntPtr]200 })[0].Enabled = $true
Assert ((Resolve "notepad").MainWindowHandle -eq [IntPtr]200) "An enabled main window lost the root to a dialog it owns"
Assert ((Resolve "nothing") -match 'appNotFound\("nothing"\)') "A missing app was found"
$apps = (List-Apps) -split "`n"
Assert ($apps.Count -eq 4 -and $apps[0] -match "^CalculatorApp .*pid=300, window=Calculator" -and $apps[3] -match "^SystemSettings .*pid=700") "list_apps did not list UWP apps by their own process: $($apps -join ' | ')"
Assert ((Resolve "tips").Id -eq 500) "A window title was not matched"
Write-Output "App resolution: UWP apps by name and title, modal dialog roots, process name before other apps' titles, enabled main window, not found and list_apps passed."

# A dead PID must never select another app whose title happens to be that number.
[OCUWin32]::Add(800, 500, "999999", 0, $true)
Assert ((Resolve "999999") -match 'appNotFound') "Missing PID fell back to another window title"
Assert ((Resolve "*") -match 'appNotFound') "Title query was interpreted as a wildcard"
Assert ((Resolve " ") -match 'must not be empty') "Empty query selected an arbitrary app"
# Main -> first dialog -> nested dialog, where both owners are disabled.
@([OCUWin32]::windows | Where-Object { $_.Handle -eq [IntPtr]200 })[0].Enabled = $false
@([OCUWin32]::windows | Where-Object { $_.Handle -eq [IntPtr]201 })[0].Enabled = $false
[OCUWin32]::Add(202, 400, "Nested", 201, $true)
Assert ((Resolve "notepad").MainWindowHandle -eq [IntPtr]202) "Nested modal root was not followed"
Write-Output "Strict PID, literal title, empty query and nested modal regressions passed."

# explorer: its topmost window is a 1x1 helper, its taskbars are always on top, and a File Explorer window sits below.
# Taskbars are apps of their own, numbered primary first and then left to right; frames below 2 px stand in for degenerate windows.
$script:frames = @{ 1000 = @(0, 0, 1, 1); 1001 = @(0, 1032, 1920, 48); 1002 = @(-1920, 1036, 1920, 48); 1003 = @(-3840, 1036, 1920, 48); 1004 = @(100, 100, 800, 600) }
function Get-CapturableWindowFrame($hwnd) {
    $f = $script:frames[[int][int64]$hwnd]
    if ($null -eq $f) { return [pscustomobject]@{ x = 0; y = 0; width = 400; height = 300 } }
    if ($f[2] -lt 2) { return $null }
    [pscustomobject]@{ x = $f[0]; y = $f[1]; width = $f[2]; height = $f[3] }
}
function Get-Process {
    @([pscustomobject]@{ Id = 900; ProcessName = "explorer"; MainWindowHandle = [IntPtr]1000; MainWindowTitle = "" },
      [pscustomobject]@{ Id = 400; ProcessName = "notepad"; MainWindowHandle = [IntPtr]200; MainWindowTitle = "a.txt - Notepad" })
}
[OCUWin32]::windows.Clear()
[OCUWin32]::Add(1000, 900, "", 0, $true, "Shell_InputSwitchTopLevelWindow")
[OCUWin32]::Add(1003, 900, "", 0, $true, "Shell_SecondaryTrayWnd")
[OCUWin32]::Add(1001, 900, "", 0, $true, "Shell_TrayWnd")
[OCUWin32]::Add(1002, 900, "", 0, $true, "Shell_SecondaryTrayWnd")
[OCUWin32]::Add(1004, 900, "Downloads - File Explorer", 0, $true, "CabinetWClass")
Assert ((Resolve "Taskbar").MainWindowHandle -eq [IntPtr]1001) "'Taskbar' did not resolve to Shell_TrayWnd"
Assert ((Resolve "taskbar 2").MainWindowHandle -eq [IntPtr]1003) "'Taskbar 2' was not the leftmost secondary taskbar"
Assert ((Resolve "Taskbar 3").MainWindowHandle -eq [IntPtr]1002) "'Taskbar 3' was not the next secondary taskbar"
Assert ((Resolve "Taskbar 4") -match 'appNotFound') "A missing taskbar number was found"
Assert ((Resolve "explorer").MainWindowHandle -eq [IntPtr]1004) "explorer did not prefer its File Explorer window over the 1x1 helper and the taskbars"
$script:frames[1004] = @(0, 0, 1, 1)
Assert ((Resolve "explorer").MainWindowHandle -eq [IntPtr]1001) "explorer with no usable window did not fall back to the taskbar"
$apps = (List-Apps) -split "`n"
Assert ($apps.Count -eq 3 -and $apps[0] -match "^Taskbar -- explorer .*window=Taskbar at 0,1032 1920x48" -and $apps[1] -match "^Taskbar 2 " -and $apps[2] -match "^Taskbar 3 ") "list_apps did not list the taskbars on their own: $($apps -join ' | ')"
Write-Output "Taskbars: named primary first then left to right, explorer prefers a usable window then the taskbar, list_apps lists them."

# Windows of one app: a main window, a second top-level window, an owned tool window, an owned WPF-style popup, a
# #32768 menu, an unowned topmost popup, a tooltip and a hidden-size popup. Another app owns window 3000.
function Limit-Text($text, $limit) { [string]$text }
function Get-VisiblePopupFrame($hwnd) { if ([int64]$hwnd -eq 2007) { return $null }; [pscustomobject]@{ x = 10; y = 10; width = 120; height = 60 } }
$script:frames = @{}
function Get-CapturableWindowFrame($hwnd) { [pscustomobject]@{ x = 0; y = 0; width = 400; height = 300 } }
function Get-Process {
    @([pscustomobject]@{ Id = 950; ProcessName = "fixture"; MainWindowHandle = [IntPtr]2000; MainWindowTitle = "Fixture Main" },
      [pscustomobject]@{ Id = 960; ProcessName = "other"; MainWindowHandle = [IntPtr]3000; MainWindowTitle = "Other" })
}
$WS_POPUP = [uint32]2147483648; $WS_OVERLAPPEDWINDOW = [uint32]0x00CF0000
[OCUWin32]::windows.Clear()
[OCUWin32]::Add(2004, 950, "", 0, $true, "#32768", $WS_POPUP, 0)
[OCUWin32]::Add(2003, 950, "", 2000, $true, "HwndWrapper[popup]", $WS_POPUP, 0)
[OCUWin32]::Add(2005, 950, "", 2001, $true, "Chrome_WidgetWin_2", $WS_POPUP, 0x8)
[OCUWin32]::Add(2006, 950, "", 2000, $true, "tooltips_class32", $WS_POPUP, 0x8)
[OCUWin32]::Add(2007, 950, "", 2000, $true, "HwndWrapper[tiny]", $WS_POPUP, 0)
[OCUWin32]::Add(2002, 950, "Find", 2000, $true, "#32770", $WS_OVERLAPPEDWINDOW, 0)
[OCUWin32]::Add(2001, 950, "Fixture Second", 0, $true, "HwndWrapper[second]", $WS_OVERLAPPEDWINDOW, 0)
[OCUWin32]::Add(2000, 950, "Fixture Main", 0, $true, "HwndWrapper[main]", $WS_OVERLAPPEDWINDOW, 0)
[OCUWin32]::Add(3000, 960, "fixture - Other", 0, $true, "OtherClass", $WS_OVERLAPPEDWINDOW, 0)
function ResolveId($query, $id) { try { Resolve-WindowById $query $id } catch { $_.Exception.Message } }
Assert ((ResolveId "Fixture Main" 2001).MainWindowHandle -eq [IntPtr]2001) "A second window was not resolved when the app was named by its main window's title"
Assert ((ResolveId "fixture" 2002).MainWindowHandle -eq [IntPtr]2002) "An owned window was not resolved by window_id"
Assert ((ResolveId "950" 2001).MainWindowHandle -eq [IntPtr]2001) "A window was not resolved by pid"
Assert ((ResolveId "other" 2001) -match "belongs to fixture") "A window of another app was accepted"
Assert ((ResolveId "fixture" 3000) -match "belongs to other") "A title containing an app name overrode process identity"
Assert ((ResolveId "fixture" 9999) -match '^windowNotFound') "A missing window_id was not reported"
$main = Resolve-App "Fixture Main"
$popups = @(Get-PopupWindows $main | ForEach-Object { [long]$_.MainWindowHandle })
Assert (($popups -join ",") -eq "2003") "Included a popup without proven ownership of the target window: $($popups -join ',')"
$listed = @(((List-Windows "fixture") | ConvertFrom-Json).windows)
$find = $listed | Where-Object window_id -eq 2002
$secondWindow = $listed | Where-Object window_id -eq 2001
Assert ($listed.Count -eq 7 -and $listed[0].window_id -eq 2004 -and $listed[0].kind -eq 'popup' -and
    $find.kind -eq 'owned' -and $find.title -eq 'Find' -and $find.owner_window_id -eq 2000 -and
    $secondWindow.kind -eq 'window' -and $secondWindow.bounds.w -eq 400 -and
    @($listed | Where-Object window_id -eq 3000).Count -eq 0) "list_windows did not return the app's windows"
Write-Output "Windows: window_id by title, pid and owned window, other-app refusal, missing id, popup classification and list_windows passed."

# A Tauri/WebView2 app: its topmost window is a 16x16 singleton helper, its main window sits below.
function Get-CapturableWindowFrame($hwnd) { if ($script:capturable -contains [int][int64]$hwnd) { [pscustomobject]@{ x = 0; y = 0; width = 800; height = 600 } } else { $null } }
function Get-Process { @([pscustomobject]@{ Id = 1200; ProcessName = "modeling-agent"; MainWindowHandle = [IntPtr]1201; MainWindowTitle = "" }) }
[OCUWin32]::windows.Clear()
[OCUWin32]::Add(1201, 1200, "", 0, $true, "tao_singleton")
[OCUWin32]::Add(1202, 1200, "Modeling Agent", 0, $true, "Tauri Window")
$script:degenerate = @{ 1201 = $true }
$script:capturable = @(1202)
foreach ($query in @("1200", "modeling-agent")) {
    Assert ((Resolve $query).MainWindowHandle -eq [IntPtr]1202) "'$query' picked the 16x16 helper over the main window"
}
$script:capturable = @()
foreach ($query in @("1200", "modeling-agent")) {
    Assert ((Resolve $query).MainWindowHandle -eq [IntPtr]1202) "'$query' with a minimized main window picked the 16x16 helper"
}
# The same windows owned by a hidden parking window (WinForms with ShowInTaskbar off): only a pid reaches them.
[OCUWin32]::windows.Clear()
[OCUWin32]::Add(1201, 1200, "", 1299, $true, "tao_singleton")
[OCUWin32]::Add(1202, 1200, "Modeling Agent", 1299, $true, "Tauri Window")
Assert ((Resolve "1200").MainWindowHandle -eq [IntPtr]1202) "A pid whose windows are all owned picked the 16x16 helper"
Write-Output "Helper windows: a pid or name prefers the main window over a 16x16 helper, captured or minimized."
# OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 turns off app launch and global input even when their switches are on.
$env:OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS = "1"; $env:OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH = "1"; $env:OPEN_COMPUTER_USE_STRICT_BACKGROUND = "1"
function Start-Process { throw "Strict background launched an app" }
try {
    Assert (-not (Test-GlobalPointerFallbackEnabled)) "Strict background left global pointer fallbacks on"
    Assert ((Resolve "not-running-app") -match 'appNotFound') "Strict background did not refuse an app launch"
} finally { Remove-Item Env:OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS, Env:OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH, Env:OPEN_COMPUTER_USE_STRICT_BACKGROUND; Remove-Item Function:Start-Process }
Write-Output "Strict background: global input and app launch stay off with their switches on."
# Production dispatch must never post to the host frame when it is mapped to another app.
$dispatch=@($ast.EndBlock.Statements|Where-Object{$_ -is [System.Management.Automation.Language.TryStatementAst] -and $_.Body.Extent.Text -match '\$operation\.tool'})
$script:windowEnabled=$true;$script:hosted=$true
function Resolve-App($query) { [pscustomobject]@{Id=300;ProcessName='hosted';MainWindowHandle=[IntPtr]90;ContentWindowHandle=91;HostProcessId=600;Hosted=$script:hosted;Enabled=$script:windowEnabled} }
function Get-ForegroundHandle { [IntPtr]::Zero }
function Get-ForegroundTakenNote { }
function Assert-InputAllowed($process) { }
function Assert-AppNotRefused($process) { }
function Assert-WindowResponds($hwnd,$name) { }
function Find-Element($process,$record) { $null }
function Invoke-TypeText($process,$text) { $false }
function Send-Key { throw 'Unexpected input delivery' }
function Send-MouseClick { throw 'Unexpected input delivery' }
function Send-Text { throw 'Unexpected input delivery' }
foreach($tool in @('click','press_key','type_text')) {
 $operation=[pscustomobject]@{tool=$tool;app='hosted';click_method='app_post';key_method='auto';key='Return';text='fixture'}
 $response=$null;Invoke-Expression $dispatch[0].Extent.Text
 Assert (-not $response.ok -and $response.error -match 'hosted app frame') "Hosted $tool was not refused: $($response|ConvertTo-Json -Compress)"
}
Write-Output 'Hosted posted click/key/text refusal passed.'

$script:windowEnabled=$false;$script:hosted=$false
$operation=[pscustomobject]@{tool='click';app='fixture';click_method='accessibility'}
$response=$null;Invoke-Expression $dispatch[0].Extent.Text
Assert (-not $response.ok -and $response.error -match 'Target window is disabled') 'Disabled unresolved window allowed input'
