param([Parameter(Mandatory = $true)][string]$RuntimePath)
$ErrorActionPreference = "Stop"
# Which windows a screen capture blacks out, and that windows in front of them stay visible, over Win32 doubles.
$tokens = $null; $errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($RuntimePath, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
$names = @("Get-RefusedWindowKind", "Hide-RefusedWindows", "Get-WindowRectFrame", "New-Frame", "Get-HiddenWindowsText", "Assert-AppNotRefused")
$functions = $ast.FindAll({ param($node) $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -in $names }, $true)
if ($functions.Count -ne $names.Count) { throw "Production screen functions missing: $($names | Where-Object { $_ -notin @($functions | ForEach-Object Name) })" }
foreach ($function in $functions) { Invoke-Expression $function.Extent.Text }
foreach ($variable in @('$RefusedWindowClasses', '$RefusedProcessNames')) {
    $assignment = $ast.Find({ param($node) $node -is [System.Management.Automation.Language.AssignmentStatementAst] -and $node.Left.Extent.Text -eq $variable }, $false)
    Invoke-Expression $assignment.Extent.Text
}
Add-Type -AssemblyName System.Drawing
Add-Type -TypeDefinition @"
using System;
using System.Collections.Generic;
public static class OCUWin32 {
 public struct RECT { public int Left, Top, Right, Bottom; }
 public class TopWindow { public IntPtr Handle; public uint ProcessId; public string ClassName; public uint ExStyle; }
 public static List<TopWindow> windows = new List<TopWindow>();
 public static Dictionary<long, RECT> rects = new Dictionary<long, RECT>();
 public static List<TopWindow> TopLevelWindows() { return windows; }
 public static bool IsIconic(IntPtr h) { return false; }
 public static int DwmGetWindowAttribute(IntPtr h, int a, out int v, int s) { v = 0; return 0; }
 public static bool GetWindowRect(IntPtr h, out RECT r) { r = rects[h.ToInt64()]; return true; }
 public static bool VisibleFrame(IntPtr h, out RECT r) { r = rects[h.ToInt64()]; return true; }
 public static Dictionary<long, string> classes = new Dictionary<long, string>();
 public static string ClassName(IntPtr h) { return classes.ContainsKey(h.ToInt64()) ? classes[h.ToInt64()] : ""; }
 public static void Add(long handle, uint pid, string className, uint exStyle, int x, int y, int w, int h) {
  TopWindow window = new TopWindow(); window.Handle = (IntPtr)handle; window.ProcessId = pid; window.ClassName = className; window.ExStyle = exStyle;
  windows.Add(window);
  RECT r; r.Left = x; r.Top = y; r.Right = x + w; r.Bottom = y + h; rects[handle] = r;
 }
}
"@
$processNames = @{ 1 = "chrome"; 2 = "cmd"; 3 = "KeePassXC"; 4 = "overlay"; 5 = "powershell" }
function Get-Process { param($Id, $ErrorAction) [pscustomobject]@{ ProcessName = $processNames[[int]$Id] } }
function Assert($condition, $message) { if (-not $condition) { throw $message } }

# Kinds: consoles by class whatever process they report, password managers and Windows Security by process.
Assert ((Get-RefusedWindowKind "cmd" "ConsoleWindowClass") -eq "terminal") "A console window was not refused"
Assert ((Get-RefusedWindowKind "WindowsTerminal" "CASCADIA_HOSTING_WINDOW_CLASS") -eq "terminal") "Windows Terminal was not refused"
Assert ((Get-RefusedWindowKind "KeePassXC" "Qt5QWindowIcon") -eq "password manager") "A password manager was not refused"
Assert ((Get-RefusedWindowKind "SecHealthUI" "ApplicationFrameWindow") -eq "Windows Security") "Windows Security was not refused"
Assert ($null -eq (Get-RefusedWindowKind "powershell" "HwndWrapper[fixture;;1]")) "A PowerShell-hosted WPF window was refused"
Assert ($null -eq (Get-RefusedWindowKind "chrome" "Chrome_WidgetWin_1")) "A browser was refused"
Write-Output "Refused kinds: console class, Windows Terminal, password manager and Windows Security refused; WPF in PowerShell and a browser allowed."

# z-order, topmost first: a layered overlay, a browser over part of a console, the console, a password manager, a WPF window.
[OCUWin32]::Add(10, 4, "Overlay", 0x80000, 0, 0, 400, 300)
[OCUWin32]::Add(11, 1, "Chrome_WidgetWin_1", 0, 100, 100, 150, 100)
[OCUWin32]::Add(12, 2, "ConsoleWindowClass", 0, 0, 0, 200, 200)
[OCUWin32]::Add(13, 3, "Qt5QWindowIcon", 0, 300, 0, 100, 100)
[OCUWin32]::Add(14, 5, "HwndWrapper[fixture;;1]", 0, 250, 200, 100, 100)
$bitmap = New-Object System.Drawing.Bitmap 400, 300
$graphics = [System.Drawing.Graphics]::FromImage($bitmap)
$graphics.Clear([System.Drawing.Color]::White)
$hidden = Hide-RefusedWindows $graphics (New-Frame 0 0 400 300)
$graphics.Dispose()
function Dark($x, $y) { $pixel = $bitmap.GetPixel($x, $y); return ($pixel.R -lt 50 -and $pixel.G -lt 50 -and $pixel.B -lt 50) }
Assert (Dark 50 50) "The visible part of the console was not blacked out"
Assert (-not (Dark 150 150)) "The browser in front of the console was blacked out"
Assert (Dark 350 50) "The password manager was not blacked out"
Assert (-not (Dark 300 250)) "The WPF window was blacked out"
Assert (@($hidden).Count -eq 2 -and (Get-HiddenWindowsText $hidden) -match "2 window\(s\).*password manager, terminal") "Hidden windows reported as: $(Get-HiddenWindowsText $hidden)"
$bitmap.Dispose()
Write-Output "Blackout: refused windows painted over where visible, windows in front kept, layered overlays not counted as covering."

# Observing or acting on a refused window fails before anything is read or sent.
[OCUWin32]::classes[21] = "ConsoleWindowClass"; [OCUWin32]::classes[22] = "HwndWrapper[fixture;;1]"
$refusal = $null
try { Assert-AppNotRefused ([pscustomobject]@{ ProcessName = "cmd"; MainWindowHandle = [IntPtr]21 }) } catch { $refusal = $_.Exception.Message }
Assert ($refusal -match "never reads or controls terminals" -and $refusal -match "is a terminal") "A console window was not refused: $refusal"
Assert-AppNotRefused ([pscustomobject]@{ ProcessName = "powershell"; MainWindowHandle = [IntPtr]22 })
Write-Output "Refusal: a console window refused before any read; a PowerShell-hosted WPF window allowed."
