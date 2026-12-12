param(
    [string]$OperationPath,
    # Keep running and answer one JSON operation per stdin line, so each call skips PowerShell startup and type
    # compilation. Responses are single lines prefixed with the record separator character and "OCU ".
    [switch]$Serve
)
if (-not $Serve -and [string]::IsNullOrWhiteSpace($OperationPath)) { throw "OperationPath is required unless -Serve is set" }

$ErrorActionPreference = "Stop"
$DefaultTextLimit = 500
$AccessibilityTreeMaxNodeCount = 1200
$AccessibilityTreeMaxDepth = 64
$MinimumScreenshotDimension = 24
$MinimumScreenshotArea = 20000
$HangProbeTimeoutMs = 1000

# Set output encoding to UTF-8 to properly handle non-ASCII characters
$OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName UIAutomationClientsideProviders

Add-Type -ReferencedAssemblies UIAutomationClient, UIAutomationTypes, UIAutomationClientsideProviders -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
using System.Text;

public static class OCUWin32 {
    [StructLayout(LayoutKind.Sequential)]
    public struct RECT {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    [StructLayout(LayoutKind.Sequential)]
    public struct POINT {
        public int X;
        public int Y;
    }

    [DllImport("user32.dll")]
    public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);

    [DllImport("user32.dll")]
    public static extern bool IsWindowVisible(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern bool IsIconic(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern int GetSystemMetrics(int index);

    [DllImport("dwmapi.dll")]
    public static extern int DwmGetWindowAttribute(IntPtr hWnd, int attribute, out int value, int valueSize);

    [DllImport("dwmapi.dll", EntryPoint = "DwmGetWindowAttribute")]
    private static extern int DwmGetWindowRect(IntPtr hWnd, int attribute, out RECT value, int valueSize);

    // The window as drawn, without the invisible resize borders that GetWindowRect includes.
    public static bool VisibleFrame(IntPtr hWnd, out RECT rect) {
        if (DwmGetWindowRect(hWnd, 9 /* DWMWA_EXTENDED_FRAME_BOUNDS */, out rect, Marshal.SizeOf(typeof(RECT))) == 0) return true;
        return GetWindowRect(hWnd, out rect);
    }

    public class TopWindow {
        public IntPtr Handle, Owner, ContentHandle;
        public uint ProcessId, HostProcessId;
        public bool Enabled, Hosted;
        public string Title, ClassName;
        public uint Style, ExStyle;
    }

    private delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr parameter);
    [DllImport("user32.dll")]
    private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr parameter);
    [DllImport("user32.dll")]
    private static extern IntPtr GetWindow(IntPtr hwnd, uint command);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr FindWindowEx(IntPtr parent, IntPtr after, string className, string title);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetWindowText(IntPtr hwnd, System.Text.StringBuilder text, int size);

    // Visible top-level windows in z-order, topmost first. A UWP app's window is an ApplicationFrameWindow that
    // belongs to ApplicationFrameHost.exe; it is reported under the pid of the app whose CoreWindow it hosts.
    public static System.Collections.Generic.List<TopWindow> TopLevelWindows() {
        System.Collections.Generic.List<TopWindow> windows = new System.Collections.Generic.List<TopWindow>();
        EnumWindows(delegate(IntPtr hwnd, IntPtr parameter) {
            if (!IsWindowVisible(hwnd)) return true;
            TopWindow window = new TopWindow();
            window.Handle = hwnd;
            window.Owner = GetWindow(hwnd, 4 /* GW_OWNER */);
            window.Enabled = IsWindowEnabled(hwnd);
            GetWindowThreadProcessId(hwnd, out window.ProcessId);
            window.HostProcessId = window.ProcessId;
            // Do not reinterpret an ordinary window just because it has a child with this class name.
            if (ClassName(hwnd) == "ApplicationFrameWindow") {
                IntPtr core = FindWindowEx(hwnd, IntPtr.Zero, "Windows.UI.Core.CoreWindow", null);
                uint corePid;
                if (core != IntPtr.Zero && GetWindowThreadProcessId(core, out corePid) != 0 && corePid != 0) {
                    window.Hosted = corePid != window.ProcessId;
                    window.ContentHandle = core;
                    window.ProcessId = corePid;
                }
            }
            window.ClassName = ClassName(hwnd);
            window.Style = (uint)GetWindowLong(hwnd, -16);
            window.ExStyle = (uint)GetWindowLong(hwnd, -20);
            System.Text.StringBuilder title = new System.Text.StringBuilder(512);
            GetWindowText(hwnd, title, title.Capacity);
            window.Title = title.ToString();
            windows.Add(window);
            return true;
        }, IntPtr.Zero);
        return windows;
    }

    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool PrintWindow(IntPtr hwnd, IntPtr hdc, uint flags);

    [DllImport("user32.dll")]
    public static extern bool GetClientRect(IntPtr hwnd, out RECT rect);

    [DllImport("user32.dll")]
    public static extern IntPtr ChildWindowFromPointEx(IntPtr hwnd, POINT point, uint flags);

    [DllImport("user32.dll")]
    public static extern bool IsWindowEnabled(IntPtr hwnd);

    [DllImport("user32.dll")]
    public static extern bool IsChild(IntPtr parent, IntPtr child);

    [DllImport("user32.dll")]
    public static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint processId);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassName(IntPtr hwnd, System.Text.StringBuilder name, int count);

    public static string WindowClass(IntPtr hwnd, uint expectedProcessId) {
        uint pid;
        if (hwnd == IntPtr.Zero || GetWindowThreadProcessId(hwnd, out pid) == 0 || pid != expectedProcessId)
            return null;
        var name = new System.Text.StringBuilder(256);
        return GetClassName(hwnd, name, name.Capacity) > 0 ? name.ToString() : null;
    }

    // Hit-test inside the requested window, never against the desktop occluder.
    public static IntPtr ClickTarget(IntPtr root, int x, int y) {
        uint rootPid; GetWindowThreadProcessId(root, out rootPid);
        IntPtr current = root;
        for (int depth = 0; depth < 64; depth++) {
            uint pid; GetWindowThreadProcessId(current, out pid);
            if (rootPid == 0 || pid != rootPid || (current != root && !IsChild(root, current)))
                throw new InvalidOperationException("Click target process/window changed; observe again.");
            if (!IsWindowEnabled(current))
                throw new InvalidOperationException("Click target is disabled.");
            POINT point = new POINT { X = x, Y = y }; RECT client;
            if (!ScreenToClient(current, ref point) || !GetClientRect(current, out client) ||
                point.X < client.Left || point.Y < client.Top || point.X >= client.Right || point.Y >= client.Bottom)
                throw new InvalidOperationException("Posted click is outside the target client area; use accessibility for window chrome.");
            // Skip hidden children, but keep disabled controls so they are refused,
            // rather than delivering their click to the parent underneath them.
            IntPtr child = ChildWindowFromPointEx(current, point, 1);
            if (child == IntPtr.Zero || child == current) return current;
            current = child;
        }
        throw new InvalidOperationException("Click target hierarchy is too deep.");
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct GUITHREADINFO {
        public int cbSize, flags;
        public IntPtr hwndActive, hwndFocus, hwndCapture, hwndMenuOwner, hwndMoveSize, hwndCaret;
        public RECT rcCaret;
    }

    [DllImport("user32.dll")]
    private static extern bool GetGUIThreadInfo(uint threadId, ref GUITHREADINFO info);

    // The window with keyboard focus on the target window's own GUI thread, or zero when that thread has none.
    public static IntPtr FocusedWindow(IntPtr window) {
        uint pid;
        uint thread = GetWindowThreadProcessId(window, out pid);
        GUITHREADINFO info = new GUITHREADINFO();
        info.cbSize = Marshal.SizeOf(typeof(GUITHREADINFO));
        if (thread == 0 || !GetGUIThreadInfo(thread, ref info)) return IntPtr.Zero;
        uint focusPid;
        if (info.hwndFocus == IntPtr.Zero || GetWindowThreadProcessId(info.hwndFocus, out focusPid) == 0 || focusPid != pid)
            return IntPtr.Zero;
        return info.hwndFocus;
    }

    public static string ClassName(IntPtr hwnd) {
        StringBuilder name = new StringBuilder(256);
        return GetClassName(hwnd, name, name.Capacity) > 0 ? name.ToString() : "";
    }

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")]
    public static extern int GetWindowLong(IntPtr hwnd, int index);

    [DllImport("user32.dll")]
    public static extern bool ScreenToClient(IntPtr hWnd, ref POINT point);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern bool PostMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr SendMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr SendMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, string lParam);

    [DllImport("user32.dll")]
    public static extern uint GetClipboardSequenceNumber();

    [DllImport("user32.dll", EntryPoint = "SendMessageW")]
    private static extern IntPtr SendMessageOut(IntPtr hWnd, UInt32 msg, out int wParam, out int lParam);

    [DllImport("user32.dll", EntryPoint = "SendMessageW", CharSet = CharSet.Unicode)]
    private static extern IntPtr SendMessageBuffer(IntPtr hWnd, UInt32 msg, IntPtr wParam, System.Text.StringBuilder lParam);

    // EM_GETSEL through pointers, so offsets past 65535 are not cut to 16 bits.
    public static int[] EditSelection(IntPtr hwnd) {
        int start, end;
        SendMessageOut(hwnd, 0x00B0, out start, out end);
        return new int[] { start, end };
    }

    public static string WindowText(IntPtr hwnd) {
        int length = (int)SendMessage(hwnd, 0x000E /* WM_GETTEXTLENGTH */, IntPtr.Zero, IntPtr.Zero);
        var buffer = new System.Text.StringBuilder(length + 1);
        SendMessageBuffer(hwnd, 0x000D /* WM_GETTEXT */, (IntPtr)(length + 1), buffer);
        return buffer.ToString();
    }

    [DllImport("user32.dll")]
    private static extern bool IsWindow(IntPtr hWnd);
    [DllImport("user32.dll")]
    private static extern bool IsHungAppWindow(IntPtr hWnd);
    [DllImport("kernel32.dll", EntryPoint = "SetLastError")]
    private static extern void ClearLastError(uint error);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr SendMessageTimeout(IntPtr hWnd, UInt32 msg, IntPtr wParam, IntPtr lParam, uint flags, uint timeout, out IntPtr result);

    // A window whose thread has stopped pumping messages: Windows already flags it hung, or it does not answer
    // WM_NULL within timeoutMs. A handle that is no longer a window is not called hung.
    public static bool IsHung(IntPtr hWnd, uint timeoutMs) {
        IntPtr result;
        if (!IsWindow(hWnd)) return false;
        if (IsHungAppWindow(hWnd)) return true;
        ClearLastError(0);
        if (SendMessageTimeout(hWnd, 0 /* WM_NULL */, IntPtr.Zero, IntPtr.Zero,
            0x0022 /* SMTO_ABORTIFHUNG | SMTO_ERRORONEXIT */, timeoutMs, out result) != IntPtr.Zero) return false;
        int error = Marshal.GetLastWin32Error();
        if (error == 0 || error == 1460 /* ERROR_TIMEOUT */) return true;
        // A rejected probe (e.g. UIPI) is not evidence that the app hung.
        throw new System.ComponentModel.Win32Exception(error, "Window response probe failed");
    }

    [DllImport("user32.dll")]
    public static extern bool SetProcessDpiAwarenessContext(IntPtr value);

    [DllImport("user32.dll")]
    public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr value);

    [DllImport("user32.dll")]
    public static extern bool SetCursorPos(int x, int y);

    [DllImport("user32.dll")]
    public static extern bool GetCursorPos(out POINT point);

    [DllImport("user32.dll")]
    public static extern IntPtr WindowFromPoint(POINT point);
    [DllImport("user32.dll")]
    public static extern IntPtr GetAncestor(IntPtr hwnd, uint flags);
    [DllImport("user32.dll")]
    public static extern short GetAsyncKeyState(int key);
    [DllImport("user32.dll")]
    public static extern IntPtr GetThreadDpiAwarenessContext();
    [DllImport("user32.dll")]
    public static extern int GetAwarenessFromDpiAwarenessContext(IntPtr context);

    [StructLayout(LayoutKind.Sequential)]
    public struct MOUSEINPUT {
        public int dx, dy;
        public uint mouseData, flags, time;
        public UIntPtr extra;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct KEYBDINPUT {
        public ushort key, scan;
        public uint flags, time;
        public UIntPtr extra;
    }
    [StructLayout(LayoutKind.Explicit)]
    public struct INPUTUNION {
        [FieldOffset(0)] public MOUSEINPUT mouse;
        [FieldOffset(0)] public KEYBDINPUT keyboard;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct INPUT { public uint type; public INPUTUNION data; }
    [DllImport("user32.dll", SetLastError = true)]
    private static extern uint SendInput(uint count, INPUT[] inputs, int size);
    private static void Send(INPUT input) {
        if (SendInput(1, new[] { input }, Marshal.SizeOf(typeof(INPUT))) != 1)
            throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error(), "SendInput failed (possibly blocked by desktop/integrity restrictions)");
    }
    public static void MouseInput(uint flags, int data) {
        INPUT input = new INPUT();
        input.data.mouse.flags = flags;
        input.data.mouse.mouseData = unchecked((uint)data);
        Send(input);
    }
    public static void KeyInput(int key, bool up) {
        INPUT input = new INPUT(); input.type = 1;
        input.data.keyboard.key = (ushort)key;
        input.data.keyboard.flags = (up ? 2u : 0u) | ((key >= 0x21 && key <= 0x2e) ? 1u : 0u);
        Send(input);
    }

    [DllImport("user32.dll")]
    public static extern IntPtr GetForegroundWindow();

    [DllImport("user32.dll")]
    public static extern bool SetForegroundWindow(IntPtr hWnd);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr OpenProcess(uint access, bool inherit, uint processId);
    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);
    [DllImport("advapi32.dll", SetLastError = true)]
    private static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true)]
    private static extern bool GetTokenInformation(IntPtr token, int infoClass, IntPtr info, int length, out int returned);
    [DllImport("advapi32.dll")]
    private static extern IntPtr GetSidSubAuthorityCount(IntPtr sid);
    [DllImport("advapi32.dll")]
    private static extern IntPtr GetSidSubAuthority(IntPtr sid, uint index);

    // The process's mandatory integrity level (0x2000 medium, 0x3000 high, 0x4000 system), or -1 if unreadable.
    public static int IntegrityLevel(uint processId) {
        IntPtr process = OpenProcess(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, false, processId);
        if (process == IntPtr.Zero) return -1;
        IntPtr token = IntPtr.Zero, buffer = IntPtr.Zero;
        try {
            if (!OpenProcessToken(process, 0x0008 /* TOKEN_QUERY */, out token)) return -1;
            int length;
            GetTokenInformation(token, 25 /* TokenIntegrityLevel */, IntPtr.Zero, 0, out length);
            if (length <= 0) return -1;
            buffer = Marshal.AllocHGlobal(length);
            if (!GetTokenInformation(token, 25, buffer, length, out length)) return -1;
            IntPtr sid = Marshal.ReadIntPtr(buffer); // TOKEN_MANDATORY_LABEL.Label.Sid
            int count = Marshal.ReadByte(GetSidSubAuthorityCount(sid));
            return count == 0 ? -1 : Marshal.ReadInt32(GetSidSubAuthority(sid, (uint)(count - 1)));
        } finally {
            if (buffer != IntPtr.Zero) Marshal.FreeHGlobal(buffer);
            if (token != IntPtr.Zero) CloseHandle(token);
            CloseHandle(process);
        }
    }
}

// The managed UI Automation client loads its providers for Win32 controls (Edit, Button, ComboBox, list views...)
// on first use, but that load fails when the caller is PowerShell's dynamic code, and every such control then shows
// as a bare pane without patterns. Registering the same providers through the public API from compiled code works.
public static class OCUAutomationProviders {
    public static bool Register() {
        try {
            System.Windows.Automation.ClientSettings.RegisterClientSideProviders(
                UIAutomationClientsideProviders.UIAutomationClientSideProviders.ClientSideProviderDescriptionTable);
            return true;
        } catch (Exception) {
            return false;
        }
    }
}
"@
[void][OCUAutomationProviders]::Register()

$WM_SETTEXT = 0x000C
$WM_MOUSEMOVE = 0x0200
$WM_MOUSEHOVER = 0x02A1
$WM_LBUTTONDOWN = 0x0201
$WM_LBUTTONUP = 0x0202
$WM_RBUTTONDOWN = 0x0204
$WM_RBUTTONUP = 0x0205
$WM_MBUTTONDOWN = 0x0207
$WM_MBUTTONUP = 0x0208
$WM_MOUSEWHEEL = 0x020A
$WM_MOUSEHWHEEL = 0x020E
$WM_KEYDOWN = 0x0100
$WM_KEYUP = 0x0101
$WM_CHAR = 0x0102
$EM_SETSEL = 0x00B1
$EM_REPLACESEL = 0x00C2
$EM_CANUNDO = 0x00C6
$EM_SCROLLCARET = 0x00B7
$BM_CLICK = 0x00F5
$WM_CUT = 0x0300
$WM_COPY = 0x0301
$WM_PASTE = 0x0302
$WM_UNDO = 0x0304
$GWL_STYLE = -16
$ES_READONLY = 0x0800

# Screenshot coordinates, UIA bounding rectangles and the windowBounds recorded in
# the operation file are physical pixels, while a DPI-unaware PowerShell process
# reports virtualized metrics from GetSystemMetrics/GetWindowRect. That mismatch
# makes the capturable-window checks reject windows sitting outside the
# virtualized screen and shifts every screenshot coordinate, so pin the process to
# the physical coordinate space before any bounds check runs.
$DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = [IntPtr](-4)
try { [void][OCUWin32]::SetProcessDpiAwarenessContext($DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2) } catch { }
# The host may already have selected process awareness. A thread override must
# succeed; silently using virtualized coordinates can target another location.
$previousDpi = [OCUWin32]::SetThreadDpiAwarenessContext($DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)
if ($previousDpi -eq [IntPtr]::Zero -or
    [OCUWin32]::GetAwarenessFromDpiAwarenessContext([OCUWin32]::GetThreadDpiAwarenessContext()) -ne 2) {
    throw "Cannot establish per-monitor physical coordinates for the Windows bridge."
}

# Real system input is a deliberate opt-in: it moves the user's pointer and can
# change foreground focus, so the default Windows path stays on UIA patterns and
# Win32 window messages.
$MOUSEEVENTF_LEFTDOWN = 0x0002
$MOUSEEVENTF_LEFTUP = 0x0004
$MOUSEEVENTF_RIGHTDOWN = 0x0008
$MOUSEEVENTF_RIGHTUP = 0x0010
$MOUSEEVENTF_MIDDLEDOWN = 0x0020
$MOUSEEVENTF_MIDDLEUP = 0x0040
$MOUSEEVENTF_WHEEL = 0x0800
$MOUSEEVENTF_HWHEEL = 0x1000

function Test-EnvFlagEnabled([string]$name) {
    $value = [Environment]::GetEnvironmentVariable($name)
    if ([string]::IsNullOrWhiteSpace($value)) {
        return $false
    }
    $normalized = $value.Trim().ToLowerInvariant()
    return @("1", "true", "yes", "on") -contains $normalized
}

function New-Frame($x, $y, $width, $height) {
    if ($width -lt 0 -or $height -lt 0) {
        return $null
    }
    [pscustomobject]@{
        x = [double]$x
        y = [double]$y
        width = [double]$width
        height = [double]$height
    }
}

function ConvertTo-LParam([int]$x, [int]$y) {
    $packed = (($y -band 0xffff) -shl 16) -bor ($x -band 0xffff)
    [IntPtr]$packed
}

function ConvertTo-WheelWParam([int]$delta) {
    $packed = (($delta -band 0xffff) -shl 16)
    [IntPtr]$packed
}

function Get-WindowRectFrame([IntPtr]$hwnd) {
    $rect = New-Object OCUWin32+RECT
    if ([OCUWin32]::GetWindowRect($hwnd, [ref]$rect)) {
        return New-Frame $rect.Left $rect.Top ($rect.Right - $rect.Left) ($rect.Bottom - $rect.Top)
    }
    return $null
}

function Get-VirtualScreenFrame {
    $x = [OCUWin32]::GetSystemMetrics(76)
    $y = [OCUWin32]::GetSystemMetrics(77)
    $width = [OCUWin32]::GetSystemMetrics(78)
    $height = [OCUWin32]::GetSystemMetrics(79)
    if ($width -le 0 -or $height -le 0) {
        return $null
    }
    return New-Frame $x $y $width $height
}

function Test-FrameIntersectsVirtualScreen($frame) {
    if ($null -eq $frame) {
        return $false
    }
    $virtualScreen = Get-VirtualScreenFrame
    if ($null -eq $virtualScreen) {
        return $false
    }
    return (
        $frame.x -lt ($virtualScreen.x + $virtualScreen.width) -and
        ($frame.x + $frame.width) -gt $virtualScreen.x -and
        $frame.y -lt ($virtualScreen.y + $virtualScreen.height) -and
        ($frame.y + $frame.height) -gt $virtualScreen.y
    )
}

function Test-CapturableFrame($frame) {
    if ($null -eq $frame) {
        return $false
    }
    if ($frame.width -lt $MinimumScreenshotDimension -or $frame.height -lt $MinimumScreenshotDimension) {
        return $false
    }
    if (($frame.width * $frame.height) -lt $MinimumScreenshotArea) {
        return $false
    }
    return Test-FrameIntersectsVirtualScreen $frame
}

function Get-CapturableWindowFrame([IntPtr]$hwnd) {
    if ($hwnd -eq [IntPtr]::Zero) {
        return $null
    }
    if (-not [OCUWin32]::IsWindowVisible($hwnd) -or [OCUWin32]::IsIconic($hwnd)) {
        return $null
    }
    try {
        [int]$cloaked = 0
        $result = [OCUWin32]::DwmGetWindowAttribute($hwnd, 14, [ref]$cloaked, 4)
        if ($result -ne 0 -or $cloaked -ne 0) {
            return $null
        }
    } catch {
        # An unknown DWM visibility state is not a trustworthy screenshot
        # source. Keep the accessibility tree, but fail closed for the image.
        return $null
    }
    $frame = Get-WindowRectFrame $hwnd
    if (-not (Test-CapturableFrame $frame)) {
        return $null
    }
    return $frame
}

function Get-ElementFrame($element, $windowBounds) {
    try {
        $rect = $element.Current.BoundingRectangle
        if ($rect.IsEmpty -or $rect.Width -le 0 -or $rect.Height -le 0) {
            return $null
        }
        if ($null -ne $windowBounds) {
            return New-Frame ($rect.X - $windowBounds.x) ($rect.Y - $windowBounds.y) $rect.Width $rect.Height
        }
        return New-Frame $rect.X $rect.Y $rect.Width $rect.Height
    } catch {
        return $null
    }
}

function Get-ScreenPoint($localFrame, $windowBounds) {
    Assert-UsableWindowBounds $windowBounds
    if ($null -eq $localFrame) {
        throw "No usable element frame is available for screenshot-coordinate input."
    }
    [pscustomobject]@{
        x = [int][math]::Round($windowBounds.x + $localFrame.x + ($localFrame.width / 2))
        y = [int][math]::Round($windowBounds.y + $localFrame.y + ($localFrame.height / 2))
    }
}

# Set while an action targets a popup (a menu or dropdown list): popups are often below the size an app window
# needs for a screenshot, so they are held to the visibility check that found them instead.
$script:PopupTargetHwnd = [IntPtr]::Zero
# What an action actually did, when that differs from what the tool name says; returned beside the snapshot.
$script:ActionNotes = New-Object System.Collections.Generic.List[string]
function Add-ActionNote([string]$note) { if (-not [string]::IsNullOrWhiteSpace($note)) { $script:ActionNotes.Add($note) } }

function Test-PopupTarget([IntPtr]$hwnd) {
    return [long]$script:PopupTargetHwnd -ne 0 -and [long]$hwnd -eq [long]$script:PopupTargetHwnd
}

function Get-TargetWindowFrame([IntPtr]$hwnd) {
    if (Test-PopupTarget $hwnd) { return Get-VisiblePopupFrame $hwnd }
    return Get-CapturableWindowFrame $hwnd
}

function Assert-UsableWindowBounds($windowBounds) {
    if ([long]$script:PopupTargetHwnd -ne 0 -and $null -ne $windowBounds -and $windowBounds.width -ge 20 -and $windowBounds.height -ge 20 -and (Test-FrameIntersectsVirtualScreen $windowBounds)) {
        return
    }
    if (-not (Test-CapturableFrame $windowBounds)) {
        throw "No usable screenshot coordinates are available. Restore a visible, non-minimized, on-screen window and run get_app_state again."
    }
}

# OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 overrides the switches for physical input, app launch and SetFocus.
function Test-GlobalPointerFallbackEnabled {
    return (-not (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_STRICT_BACKGROUND")) -and (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS")
}

# The foreground window belongs to the target app now but did not before the action. Windows lets an app take the
# foreground when it handles input (a dialog it opens), so this can follow even a background action.
function Get-ForegroundHandle { return [OCUWin32]::GetForegroundWindow() }

function Get-ForegroundTakenNote([IntPtr]$before, $process) {
    $now = Get-ForegroundHandle
    if ($now -eq $before -or $now -eq [IntPtr]::Zero) { return $null }
    [uint32]$owner = 0
    [void][OCUWin32]::GetWindowThreadProcessId($now, [ref]$owner)
    if ([int]$owner -ne $process.Id) { return $null }
    return "The foreground moved to $($process.ProcessName) during this action (window $([long]$now)). The runtime did not activate it; the app took the foreground itself."
}

function Assert-GlobalInputTarget([IntPtr]$hwnd, [bool]$AllowActivation = $true) {
    if (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_STRICT_BACKGROUND") { throw "Global input is refused: OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 rules out input that may move the system pointer or change foreground focus; nothing was sent." }
    if (-not (Test-GlobalPointerFallbackEnabled)) { throw "Global input requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1" }
    if ($null -eq (Get-TargetWindowFrame $hwnd)) { throw "Global input requires a visible, usable target window. Run get_app_state again." }
    if ([OCUWin32]::GetForegroundWindow() -ne $hwnd -and $AllowActivation) {
        [void][OCUWin32]::SetForegroundWindow($hwnd)
        Start-Sleep -Milliseconds 100
    }
    if ([OCUWin32]::GetForegroundWindow() -ne $hwnd) {
        throw "Global input refused: target window is not foreground. Activate the target and observe it again."
    }
}

function Assert-CurrentWindowBounds([IntPtr]$hwnd, $expected) {
    Assert-UsableWindowBounds $expected
    $current = Get-TargetWindowFrame $hwnd
    foreach ($field in @("x", "y", "width", "height")) {
        if ($null -eq $current -or [double]$current.$field -ne [double]$expected.$field) {
            throw "Window geometry changed; run get_app_state before coordinate input."
        }
    }
}

function Assert-GlobalPointerTarget([IntPtr]$hwnd, [int]$x, [int]$y, $bounds, [bool]$AllowActivation = $true) {
    Assert-CurrentWindowBounds $hwnd $bounds
    if ($x -lt $bounds.x -or $y -lt $bounds.y -or $x -ge ($bounds.x + $bounds.width) -or $y -ge ($bounds.y + $bounds.height)) {
        throw "Global input point is outside the observed target window."
    }
    Assert-GlobalInputTarget $hwnd $AllowActivation
    $point = New-Object OCUWin32+POINT
    $point.X = $x; $point.Y = $y
    $hit = [OCUWin32]::WindowFromPoint($point)
    if ($hit -eq [IntPtr]::Zero -or [OCUWin32]::GetAncestor($hit, 2) -ne $hwnd) {
        throw "Global input refused: point is covered by another window."
    }
}

function Resolve-GlobalElementPoint($element, $record, $bounds) {
    if ($null -eq $element -or @($record.runtimeId).Count -eq 0 -or
        -not (Same-RuntimeId @($element.GetRuntimeId()) @($record.runtimeId))) {
        throw "Observed element is no longer available; run get_app_state before physical input."
    }
    $current = Get-ElementFrame $element $bounds
    foreach ($field in @("x", "y", "width", "height")) {
        if ($null -eq $current -or $null -eq $record.frame -or
            [math]::Abs([double]$current.$field - [double]$record.frame.$field) -gt 1) {
            throw "Element geometry changed; run get_app_state before physical input."
        }
    }
    return Get-ScreenPoint $current $bounds
}

function Send-GlobalMouseMove([IntPtr]$hwnd, [int]$x, [int]$y, $bounds, [bool]$AllowActivation = $true) {
    Assert-GlobalPointerTarget $hwnd $x $y $bounds $AllowActivation
    if (-not [OCUWin32]::SetCursorPos($x, $y)) { throw "SetCursorPos failed" }
    Assert-GlobalPointerTarget $hwnd $x $y $bounds $false
}

function Send-GlobalMouseClick([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$button, [int]$count, $bounds) {
    if ($button -notin @("left", "right", "middle")) { throw "Unsupported global mouse button: $button" }
    if ($count -lt 1 -or $count -gt 3) { throw "Global click_count must be between 1 and 3." }
    $down = $MOUSEEVENTF_LEFTDOWN; $up = $MOUSEEVENTF_LEFTUP; $virtualKey = 1
    if ($button -eq "right") { $down = $MOUSEEVENTF_RIGHTDOWN; $up = $MOUSEEVENTF_RIGHTUP; $virtualKey = 2 }
    elseif ($button -eq "middle") { $down = $MOUSEEVENTF_MIDDLEDOWN; $up = $MOUSEEVENTF_MIDDLEUP; $virtualKey = 4 }
    if ([OCUWin32]::GetAsyncKeyState($virtualKey) -lt 0) { throw "Mouse button is already held; global input refused." }
    Send-GlobalMouseMove $hwnd $screenX $screenY $bounds
    for ($i = 0; $i -lt [math]::Max(1, $count); $i++) {
        Assert-GlobalPointerTarget $hwnd $screenX $screenY $bounds $false
        try {
            [OCUWin32]::MouseInput($down, 0)
            Start-Sleep -Milliseconds 30
        } finally { [OCUWin32]::MouseInput($up, 0) }
        Start-Sleep -Milliseconds 60
    }
}

function Send-MouseClick([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$button, [int]$count, $bounds, [switch]$OwnedDialog) {
    Assert-CurrentWindowBounds $hwnd $bounds
    if ($button -notin @("", "left", "right", "middle")) { throw "Unsupported posted mouse button '$button'." }
    if ($count -lt 1 -or $count -gt 3) { throw "Click count must be between 1 and 3." }
    $target = [OCUWin32]::ClickTarget($hwnd, $screenX, $screenY)
    # A native dialog button can ignore posted mouse events but still handle its
    # button message. ClickTarget has checked the current coordinates and restricted
    # the recipient to enabled windows within this dialog and process.
    if ($OwnedDialog -and $count -eq 1 -and $button -in @("", "left") -and
        $target -ne $hwnd -and [OCUWin32]::ClassName($target) -eq "Button") {
        if (-not [OCUWin32]::PostMessage($target, $BM_CLICK, [IntPtr]::Zero, [IntPtr]::Zero)) {
            throw "The file dialog button could not be clicked."
        }
        return
    }
    $point = New-Object OCUWin32+POINT
    $point.X = $screenX
    $point.Y = $screenY
    if (-not [OCUWin32]::ScreenToClient($target, [ref]$point)) { throw "ScreenToClient failed for click target." }
    $lParam = ConvertTo-LParam $point.X $point.Y

    $down = $WM_LBUTTONDOWN
    $up = $WM_LBUTTONUP
    $downFlag = 0x0001
    if ($button -eq "right") {
        $down = $WM_RBUTTONDOWN
        $up = $WM_RBUTTONUP
        $downFlag = 0x0002
    } elseif ($button -eq "middle") {
        $down = $WM_MBUTTONDOWN
        $up = $WM_MBUTTONUP
        $downFlag = 0x0010
    }

    $repeat = [math]::Max(1, $count)
    for ($i = 0; $i -lt $repeat; $i++) {
        Assert-CurrentWindowBounds $hwnd $bounds
        if ([OCUWin32]::ClickTarget($hwnd, $screenX, $screenY) -ne $target) { throw "Click target changed; observe again." }
        # A child can move inside an unchanged top-level window, retaining its HWND.
        $currentPoint = New-Object OCUWin32+POINT
        $currentPoint.X = $screenX
        $currentPoint.Y = $screenY
        if (-not [OCUWin32]::ScreenToClient($target, [ref]$currentPoint) -or
            $currentPoint.X -ne $point.X -or $currentPoint.Y -ne $point.Y) {
            throw "Click target geometry changed; observe again."
        }
        if (-not [OCUWin32]::PostMessage($target, $WM_MOUSEMOVE, [IntPtr]::Zero, $lParam)) { throw "PostMessage mouse move delivery failed." }
        try {
            if (-not [OCUWin32]::PostMessage($target, $down, [IntPtr]$downFlag, $lParam)) { throw "PostMessage mouse down delivery failed." }
            Start-Sleep -Milliseconds 35
        } finally {
            if (-not [OCUWin32]::PostMessage($target, $up, [IntPtr]::Zero, $lParam)) { throw "PostMessage mouse up delivery failed." }
        }
        Start-Sleep -Milliseconds 50
    }
}

# WPF reads the real pointer rather than posted mouse messages, so a posted click there does nothing yet reports
# success. Some other surfaces often ignore posted mouse input too; for those the result says so.
function Test-PostedMouseIgnoredClass([string]$className) { return $className -like 'HwndWrapper*' }

# Named before sending: the input may close the window that received it.
function Get-PostedMouseNote([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$what) {
    $className = ""
    try { $className = [OCUWin32]::ClassName([OCUWin32]::ClickTarget($hwnd, $screenX, $screenY)) } catch { }
    if ([string]::IsNullOrEmpty($className)) { return "${what}: posted as window messages at screen ($screenX, $screenY)." }
    $note = "${what}: posted as window messages to a $className window at screen ($screenX, $screenY)."
    if (Test-PostedMouseIgnoredClass $className) {
        $note += " WPF windows ignore posted mouse input, so it probably had no effect."
    } elseif ($className -match '^(Chrome_RenderWidgetHostHWND|Chrome_WidgetWin_\d+|Windows\.UI\.Core\.CoreWindow|UnityWndClass|SDL_app|GLFW30|MozillaWindowClass)$') {
        $note += " Windows of this kind often ignore posted mouse input; check the screenshot before relying on it."
    }
    return $note
}

function Assert-PostedClickReceived([IntPtr]$hwnd, [int]$screenX, [int]$screenY) {
    $className = [OCUWin32]::ClassName([OCUWin32]::ClickTarget($hwnd, $screenX, $screenY))
    if (Test-PostedMouseIgnoredClass $className) {
        throw "This point is in a WPF window ($className), which ignores posted mouse clicks, so nothing was sent. Use element_index on an element with an Invoke, Toggle or SelectionItem pattern, or click_method global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
    }
}

# Hover without the real pointer: mouse moves posted to the child under the point, then the hover message that
# TrackMouseEvent would have produced. Apps that react only to the real pointer will not notice.
function Send-MouseHover([IntPtr]$hwnd, [int]$screenX, [int]$screenY, $bounds) {
    Assert-CurrentWindowBounds $hwnd $bounds
    $target = [OCUWin32]::ClickTarget($hwnd, $screenX, $screenY)
    $point = New-Object OCUWin32+POINT
    $point.X = $screenX
    $point.Y = $screenY
    if (-not [OCUWin32]::ScreenToClient($target, [ref]$point)) { throw "ScreenToClient failed for hover target." }
    foreach ($dx in @(1, 0)) {
        if (-not [OCUWin32]::PostMessage($target, $WM_MOUSEMOVE, [IntPtr]::Zero, (ConvertTo-LParam ($point.X + $dx) $point.Y))) { throw "PostMessage mouse move delivery failed." }
        Start-Sleep -Milliseconds 30
    }
    Start-Sleep -Milliseconds 400
    if (-not [OCUWin32]::PostMessage($target, $WM_MOUSEHOVER, [IntPtr]::Zero, (ConvertTo-LParam $point.X $point.Y))) { throw "PostMessage hover delivery failed." }
}

function Send-Drag([IntPtr]$hwnd, [int]$fromX, [int]$fromY, [int]$toX, [int]$toY, $bounds) {
    if (Test-GlobalPointerFallbackEnabled) {
        Assert-GlobalPointerTarget $hwnd $toX $toY $bounds
        if ([OCUWin32]::GetAsyncKeyState(1) -lt 0) { throw "Mouse button is already held; global input refused." }
        Send-GlobalMouseMove $hwnd $fromX $fromY $bounds
        try {
            [OCUWin32]::MouseInput($MOUSEEVENTF_LEFTDOWN, 0)
            for ($i = 1; $i -le 12; $i++) {
                $x = [int][math]::Round($fromX + (($toX - $fromX) * $i / 12))
                $y = [int][math]::Round($fromY + (($toY - $fromY) * $i / 12))
                Send-GlobalMouseMove $hwnd $x $y $bounds $false
                Start-Sleep -Milliseconds 20
            }
        } finally { [OCUWin32]::MouseInput($MOUSEEVENTF_LEFTUP, 0) }
        return
    }
    Assert-CurrentWindowBounds $hwnd $bounds
    # A pressed button keeps the window under the start point for the whole drag
    # (mouse capture), so every message goes to that child in its client coordinates.
    $target = [OCUWin32]::ClickTarget($hwnd, $fromX, $fromY)
    $start = New-Object OCUWin32+POINT
    $start.X = $fromX
    $start.Y = $fromY
    $end = New-Object OCUWin32+POINT
    $end.X = $toX
    $end.Y = $toY
    if (-not [OCUWin32]::ScreenToClient($target, [ref]$start) -or -not [OCUWin32]::ScreenToClient($target, [ref]$end)) {
        throw "ScreenToClient failed for drag target."
    }

    $steps = 12
    $startParam = ConvertTo-LParam $start.X $start.Y
    if (-not [OCUWin32]::PostMessage($target, $WM_MOUSEMOVE, [IntPtr]::Zero, $startParam)) { throw "PostMessage mouse move delivery failed." }
    try {
        if (-not [OCUWin32]::PostMessage($target, $WM_LBUTTONDOWN, [IntPtr]1, $startParam)) { throw "PostMessage mouse down delivery failed." }
        for ($i = 1; $i -le $steps; $i++) {
            $x = [int][math]::Round($start.X + (($end.X - $start.X) * $i / $steps))
            $y = [int][math]::Round($start.Y + (($end.Y - $start.Y) * $i / $steps))
            if (-not [OCUWin32]::PostMessage($target, $WM_MOUSEMOVE, [IntPtr]1, (ConvertTo-LParam $x $y))) { throw "PostMessage mouse move delivery failed." }
            Start-Sleep -Milliseconds 20
        }
    } finally {
        if (-not [OCUWin32]::PostMessage($target, $WM_LBUTTONUP, [IntPtr]::Zero, (ConvertTo-LParam $end.X $end.Y))) { throw "PostMessage mouse up delivery failed." }
    }
}

function Send-Scroll([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$direction, [double]$pages, $bounds) {
    if (Test-GlobalPointerFallbackEnabled) {
        Send-GlobalMouseMove $hwnd $screenX $screenY $bounds
        $delta = [int][math]::Round(120 * $pages)
        if ($direction -eq "down" -or $direction -eq "left") { $delta = -1 * $delta }
        $message = $MOUSEEVENTF_WHEEL
        if ($direction -eq "left" -or $direction -eq "right") { $message = $MOUSEEVENTF_HWHEEL }
        Assert-GlobalPointerTarget $hwnd $screenX $screenY $bounds $false
        [OCUWin32]::MouseInput($message, $delta)
        Start-Sleep -Milliseconds 120
        return
    }
    # WM_MOUSEWHEEL / WM_MOUSEHWHEEL carry screen coordinates, unlike clicks.
    $lParam = ConvertTo-LParam $screenX $screenY
    $delta = [int][math]::Round(120 * $pages)
    $message = $WM_MOUSEWHEEL
    if ($direction -eq "down" -or $direction -eq "left") {
        $delta = -1 * $delta
    }
    if ($direction -eq "left" -or $direction -eq "right") {
        $message = $WM_MOUSEHWHEEL
    }
    if (-not [OCUWin32]::PostMessage($hwnd, $message, (ConvertTo-WheelWParam $delta), $lParam)) {
        throw "PostMessage wheel delivery failed."
    }
}

# A key typed on the keyboard reaches the control with keyboard focus, not the top-level window, which often
# ignores key messages (a Win32 edit control's parent frame does). Posted keys go to the same control when its
# thread reports one inside the target window, and to the window itself otherwise, as before.
function Get-PostedKeyTarget([IntPtr]$hwnd) {
    $focus = [OCUWin32]::FocusedWindow($hwnd)
    if ($focus -ne [IntPtr]::Zero -and ($focus -eq $hwnd -or [OCUWin32]::IsChild($hwnd, $focus))) {
        return $focus
    }
    return $hwnd
}

# Edit and RichEdit controls, including WinForms' superclasses (WindowsForms10.EDIT..., WindowsForms10.RichEdit20W...).
function Test-EditWindowClass([string]$className) {
    return $className -match '(^|\.)(Edit|RichEdit\w*)(\.|$)'
}

function Send-Text([IntPtr]$hwnd, [string]$text) {
    foreach ($char in $text.ToCharArray()) {
        if (-not [OCUWin32]::PostMessage($hwnd, $WM_CHAR, [IntPtr][int][char]$char, [IntPtr]::Zero)) {
            throw "PostMessage character delivery failed."
        }
        Start-Sleep -Milliseconds 8
    }
}

function Send-TextToEditHandle([IntPtr]$hwnd, [string]$text, $element) {
    if ($hwnd -eq [IntPtr]::Zero) {
        return $false
    }

    # Preserve the receiver's selection. Once a write is attempted, do not retry
    # through WM_SETTEXT: it could replace the entire value or duplicate input.
    [void][OCUWin32]::SendMessage($hwnd, $EM_REPLACESEL, [IntPtr]1, $text)
    return $true
}

function Get-VirtualKey([string]$key) {
    $normalized = $key.ToLowerInvariant()
    $map = @{
        "return" = 0x0D; "enter" = 0x0D; "tab" = 0x09; "escape" = 0x1B; "esc" = 0x1B
        "backspace" = 0x08; "back_space" = 0x08; "delete" = 0x2E; "space" = 0x20
        "left" = 0x25; "up" = 0x26; "right" = 0x27; "down" = 0x28
        "home" = 0x24; "end" = 0x23; "page_up" = 0x21; "prior" = 0x21; "page_down" = 0x22; "next" = 0x22
    }
    if ($map.ContainsKey($normalized)) {
        return $map[$normalized]
    }
    if ($normalized -match "^f([1-9]|1[0-2])$") {
        return 0x70 + [int]$Matches[1] - 1
    }
    if ($normalized -match "^kp_([0-9])$") {
        return 0x60 + [int]$Matches[1]
    }
    if ($normalized.Length -eq 1) {
        $code = [int][char]$normalized.ToUpperInvariant()[0]
        if (($code -ge 0x30 -and $code -le 0x39) -or ($code -ge 0x41 -and $code -le 0x5A)) {
            return $code
        }
    }
    throw "Unsupported key: $key"
}

function Send-Key([IntPtr]$hwnd, [string]$key, [string]$method = "auto") {
    if ($method -eq "global") {
        $parts = $key -split "\+"
        # Resolve and validate the entire chord before any key goes down.
        $vk = Get-VirtualKey $parts[-1]
        $modifiers = New-Object System.Collections.Generic.List[int]
        foreach ($part in $parts[0..([math]::Max(0, $parts.Length - 2))]) {
            if ($parts.Length -eq 1) { break }
            $modifier = switch ($part.ToLowerInvariant()) {
                "ctrl" { 0x11 }; "control" { 0x11 }; "shift" { 0x10 }; "alt" { 0x12 }
                "super" { 0x5B }; "win" { 0x5B }; "cmd" { 0x5B }
                default { throw "Unsupported key modifier: $part" }
            }
            if (-not $modifiers.Contains($modifier)) { $modifiers.Add($modifier) }
        }
        $keys = @($modifiers.ToArray()) + @($vk)
        foreach ($item in $keys) {
            if ([OCUWin32]::GetAsyncKeyState($item) -lt 0) { throw "Requested key is already held; global input refused." }
        }
        Assert-GlobalInputTarget $hwnd
        $pressed = New-Object System.Collections.Generic.List[int]
        try {
            foreach ($item in $keys) {
                Assert-GlobalInputTarget $hwnd $false
                $pressed.Add($item)
                [OCUWin32]::KeyInput($item, $false)
            }
            Start-Sleep -Milliseconds 30
        } finally {
            $cleanupErrors = @()
            for ($i = $pressed.Count - 1; $i -ge 0; $i--) {
                try { [OCUWin32]::KeyInput($pressed[$i], $true) } catch { $cleanupErrors += $_ }
            }
            if ($cleanupErrors.Count -gt 0) { throw "Global key release failed: $($cleanupErrors -join '; ')" }
        }
        return
    }
    # Apps read Ctrl, Shift and Alt from the keyboard state, which posted messages do not change, so a posted
    # ctrl+a arrives as a plain "a".
    if ($key.Length -gt 1 -and $key.Contains("+")) {
        throw "Window messages cannot carry modifier keys, so '$key' would arrive as its last key alone. Use key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
    }
    $vk = Get-VirtualKey $key
    $target = Get-PostedKeyTarget $hwnd
    if (-not [OCUWin32]::PostMessage($target, $WM_KEYDOWN, [IntPtr]$vk, [IntPtr]::Zero)) { throw "PostMessage key delivery failed." }
    try { Start-Sleep -Milliseconds 25 }
    finally {
        if (-not [OCUWin32]::PostMessage($target, $WM_KEYUP, [IntPtr]$vk, [IntPtr]::Zero)) { throw "PostMessage key release failed." }
    }
}

# A posted ctrl+a arrives as a plain "a", so the common editing chords are carried out as the commands they stand
# for: edit-control messages in a focused Edit/RichEdit, otherwise UI Automation's text pattern. Checks that can fail
# run before anything is sent; once a command is sent, a failed verification is reported as a note, never as an
# error that would invite a second delivery.
$BackgroundChords = @("ctrl+a", "ctrl+c", "ctrl+x", "ctrl+v", "ctrl+z")

function ConvertTo-ChordName([string]$key) {
    $parts = @($key.ToLowerInvariant() -split '\+' | ForEach-Object { $_.Trim() } | ForEach-Object { if ($_ -eq "control") { "ctrl" } else { $_ } })
    return ($parts -join "+")
}

function Get-ClipboardText {
    try { return [string](Get-Clipboard -Format Text -Raw) } catch { return "" }
}

function Invoke-BackgroundChord($process, [IntPtr]$hwnd, [string]$key) {
    $chord = ConvertTo-ChordName $key
    if ($BackgroundChords -notcontains $chord) {
        throw "Window messages cannot carry modifier keys, so '$key' would arrive as its last key alone. Without key_method=global, press_key carries out $($BackgroundChords -join ', ') as editing commands; other combinations need key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
    }
    $focus = Get-PostedKeyTarget $hwnd
    if ($focus -ne $hwnd) {
        $className = [OCUWin32]::ClassName($focus)
        if (-not (Test-EditWindowClass $className)) {
            throw "The focused control ($className) is not a text field, so '$key' has no background equivalent; nothing was sent. Use key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
        }
        return (Invoke-EditChord $focus $chord $className)
    }
    return (Invoke-AutomationChord $process $chord $key)
}

function Invoke-EditChord([IntPtr]$edit, [string]$chord, [string]$className) {
    $readOnly = ([OCUWin32]::GetWindowLong($edit, $GWL_STYLE) -band $ES_READONLY) -ne 0
    $before = [OCUWin32]::WindowText($edit)
    $selection = [OCUWin32]::EditSelection($edit)
    $field = "the focused $className field"
    switch ($chord) {
        "ctrl+a" {
            [void][OCUWin32]::SendMessage($edit, $EM_SETSEL, [IntPtr]0, [IntPtr](-1))
            $after = [OCUWin32]::EditSelection($edit)
            # RichEdit counts a line break as one character; WM_GETTEXT returns it as CR LF.
            $lengths = @($before.Length, ($before.Length - [regex]::Matches($before, "`r`n").Count))
            if ($after[0] -ne 0 -or $lengths -notcontains $after[1]) { return "ctrl+a: sent select-all (EM_SETSEL) to $field, but its selection is $($after[0])-$($after[1]) of $($before.Length) characters." }
            return "ctrl+a: selected all $($after[1]) characters in $field (EM_SETSEL)."
        }
        { $_ -eq "ctrl+c" -or $_ -eq "ctrl+x" } {
            if ($selection[0] -eq $selection[1]) { throw "Nothing is selected in $field, so $chord would do nothing; nothing was sent." }
            if ($chord -eq "ctrl+x" -and $readOnly) { throw "The focused text field is read-only; nothing was cut." }
            $sequence = [OCUWin32]::GetClipboardSequenceNumber()
            $message = if ($chord -eq "ctrl+c") { $WM_COPY } else { $WM_CUT }
            [void][OCUWin32]::SendMessage($edit, $message, [IntPtr]::Zero, [IntPtr]::Zero)
            $count = $selection[1] - $selection[0]
            if ([OCUWin32]::GetClipboardSequenceNumber() -eq $sequence) { return "${chord}: sent to $field, but the clipboard did not change (password fields refuse to copy)." }
            if ($chord -eq "ctrl+c") { return "ctrl+c: copied $count selected characters from $field to the clipboard (WM_COPY)." }
            return "ctrl+x: cut $count selected characters from $field to the clipboard (WM_CUT)."
        }
        "ctrl+v" {
            if ($readOnly) { throw "The focused text field is read-only; nothing was pasted." }
            $clipboard = Get-ClipboardText
            if ([string]::IsNullOrEmpty($clipboard)) { throw "The clipboard holds no text; nothing was pasted." }
            [void][OCUWin32]::SendMessage($edit, $WM_PASTE, [IntPtr]::Zero, [IntPtr]::Zero)
            if ([OCUWin32]::WindowText($edit) -ceq $before) { return "ctrl+v: sent paste (WM_PASTE) to $field, but its text did not change." }
            return "ctrl+v: pasted $($clipboard.Length) characters from the clipboard into $field (WM_PASTE)."
        }
        "ctrl+z" {
            if ($readOnly) { throw "The focused text field is read-only; nothing was undone." }
            if ([OCUWin32]::SendMessage($edit, $EM_CANUNDO, [IntPtr]::Zero, [IntPtr]::Zero) -eq [IntPtr]::Zero) { throw "$field has nothing to undo; nothing was sent." }
            [void][OCUWin32]::SendMessage($edit, $WM_UNDO, [IntPtr]::Zero, [IntPtr]::Zero)
            return "ctrl+z: undid the last edit in $field (WM_UNDO)."
        }
    }
}

# Without a focused child window (WPF, browsers, other UIA-only surfaces) the text pattern selects and reads text.
function Find-ChordTextElement($process, [string]$key) {
    $focused = $null
    try { $focused = [Windows.Automation.AutomationElement]::FocusedElement } catch { }
    if ($null -ne $focused -and $focused.Current.ProcessId -eq $process.Id) {
        $focusedType = Get-ElementControlTypeName $focused
        if ($focusedType -match "Edit|Document") { return $focused }
        # A focused window with no focused control has no keyboard target of its own; a focused button or list does.
        if ($focusedType -notmatch "Window|Pane") {
            throw "The focused control ($focusedType) is not a text field, so '$key' has no background equivalent; nothing was sent. Use key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
        }
    }
    $fields = @(Get-AllElements (Get-MainElement $process) | Where-Object { (Get-ElementControlTypeName $_) -match "Edit|Document" })
    if ($fields.Count -ne 1) {
        throw "$($process.ProcessName) has $($fields.Count) text fields and none has keyboard focus, so '$key' cannot tell which one to act on; nothing was sent. Click the field first."
    }
    return $fields[0]
}

function Invoke-AutomationChord($process, [string]$chord, [string]$key) {
    if ($chord -eq "ctrl+v") {
        $clipboard = Get-ClipboardText
        if ([string]::IsNullOrEmpty($clipboard)) { throw "The clipboard holds no text; nothing was pasted." }
        if (-not (Invoke-TypeText $process $clipboard)) { throw "No text field to paste into was found; nothing was pasted. Click the field first, or use key_method=global." }
        return "ctrl+v: typed the clipboard's $($clipboard.Length) characters into the text field."
    }
    if ($chord -ne "ctrl+a" -and $chord -ne "ctrl+c") {
        throw "'$key' has no background equivalent outside an Edit or RichEdit control; nothing was sent. Use key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
    }
    $element = Find-ChordTextElement $process $key
    $textPattern = Get-CurrentPatternOrNull $element ([Windows.Automation.TextPattern]::Pattern)
    if ($null -eq $textPattern) {
        throw "The text field exposes no UI Automation text pattern, so '$key' has no background equivalent; nothing was sent. Use key_method=global (requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1)."
    }
    if ($chord -eq "ctrl+a") {
        $textPattern.DocumentRange.Select()
        $all = [string]$textPattern.DocumentRange.GetText(-1)
        $selected = (@($textPattern.GetSelection()) | ForEach-Object { [string]$_.GetText(-1) }) -join ""
        if ($selected -cne $all) { return "ctrl+a: sent select-all through UI Automation, but $($selected.Length) of $($all.Length) characters are selected." }
        return "ctrl+a: selected all $($all.Length) characters through UI Automation."
    }
    if (Test-PasswordElement $element) { throw "Refusing to copy from a password field; nothing was copied." }
    $selected = (@($textPattern.GetSelection()) | ForEach-Object { [string]$_.GetText(-1) }) -join ""
    if ($selected.Length -eq 0) { throw "Nothing is selected in the text field, so ctrl+c would do nothing; nothing was copied." }
    Set-Clipboard -Value $selected
    return "ctrl+c: copied $($selected.Length) selected characters to the clipboard through UI Automation."
}

# Select text inside one element: edit-control messages for an Edit/RichEdit, otherwise UI Automation's text pattern.
# An empty $text selects everything. Typing then replaces the selection in the field that has keyboard focus.
function Invoke-SelectText($element, [string]$text) {
    $handle = Get-NativeWindowHandle $element
    $className = if ($handle -ne [IntPtr]::Zero) { [OCUWin32]::ClassName($handle) } else { "" }
    if ($handle -ne [IntPtr]::Zero -and (Test-EditWindowClass $className)) {
        $content = [OCUWin32]::WindowText($handle)
        $start = 0; $end = $content.Length
        if ($text -ne "") {
            $start = $content.IndexOf($text, [StringComparison]::Ordinal)
            if ($start -lt 0) { throw "The $className field does not contain the requested text; nothing was selected." }
            $end = $start + $text.Length
        }
        if ($className -match 'RichEdit') {
            # RichEdit offsets count a line break as one character; WM_GETTEXT returns it as CR LF.
            $start, $end = @($start, $end) | ForEach-Object { $_ - [regex]::Matches($content.Substring(0, $_), "`r`n").Count }
        }
        [void][OCUWin32]::SendMessage($handle, $EM_SETSEL, [IntPtr]$start, [IntPtr]$end)
        [void][OCUWin32]::SendMessage($handle, $EM_SCROLLCARET, [IntPtr]::Zero, [IntPtr]::Zero)
        $selection = [OCUWin32]::EditSelection($handle)
        if ($selection[0] -ne $start -or $selection[1] -ne $end) { return "select_text: sent EM_SETSEL($start, $end) to the $className field, but its selection is $($selection[0])-$($selection[1])." }
        return "select_text: selected characters $start-$end ($($end - $start) characters) in the $className field (EM_SETSEL)."
    }
    $textPattern = Get-CurrentPatternOrNull $element ([Windows.Automation.TextPattern]::Pattern)
    if ($null -eq $textPattern) { throw "This element is not an Edit or RichEdit control and exposes no UI Automation text pattern, so its text cannot be selected." }
    $range = $textPattern.DocumentRange
    if ($text -ne "") {
        $range = $textPattern.DocumentRange.FindText($text, $false, $false)
        if ($null -eq $range) { throw "The element does not contain the requested text; nothing was selected." }
    }
    $range.Select()
    $expected = [string]$range.GetText(-1)
    $selected = (@($textPattern.GetSelection()) | ForEach-Object { [string]$_.GetText(-1) }) -join ""
    if ($selected -cne $expected) { return "select_text: asked UI Automation to select $($expected.Length) characters, but $($selected.Length) characters are selected." }
    return "select_text: selected $($expected.Length) characters through UI Automation."
}

# UIPI can block input to higher-integrity processes; SendInput cannot identify that cause.
# For hosted windows, both the content process and the frame host must be allowed.
function Assert-InputAllowed($process) {
    $own = [OCUWin32]::IntegrityLevel([uint32]$PID)
    $targets = @([uint32]$process.Id)
    if ($process.Hosted) { $targets += [uint32]$process.HostProcessId }
    foreach ($targetId in $targets) {
        $target = [OCUWin32]::IntegrityLevel($targetId)
        if ($targetId -eq 0 -or $target -lt 0 -or $own -lt 0) {
            throw "Cannot verify process integrity levels; no input was sent. Check that the target is still running and accessible, then observe it again."
        }
        if ($target -gt $own) {
            throw "$($process.ProcessName) or its window host runs elevated, at a higher integrity level than Open Computer Use. No input was sent. Run the app without elevation, or run Open Computer Use elevated."
        }
    }
}

function Resolve-App([string]$query, [switch]$NoLaunch, [switch]$SkipModal) {
    $normalized = $query.Trim()
    if ([string]::IsNullOrWhiteSpace($normalized)) { throw "app query must not be empty" }
    $processQuery = $normalized
    if ($processQuery.EndsWith(".exe", [System.StringComparison]::OrdinalIgnoreCase)) {
        $processQuery = $processQuery.Substring(0, $processQuery.Length - 4)
    }
    $windows = @(Get-AppWindows)
    $pidValue = 0
    $wideNumber = [long]0
    $isPid = [int]::TryParse($normalized, [ref]$pidValue) -or [long]::TryParse($normalized, [ref]$wideNumber)
    $match = $null
    # A numeric PID is an identity, never a fallback title or executable name.
    if ($isPid) {
        $match = Select-AppWindow @($windows | Where-Object { $_.Id -eq $pidValue })
        if ($null -eq $match) {
            # A process whose only windows are owned dialogs (a browser's file dialog), or a window_id from
            # list_windows given as the app.
            $long = [long]0; [void][long]::TryParse($normalized, [ref]$long)
            $allWindows = @(Get-AppWindows -IncludeOwned)
            $match = Select-AppWindow @($allWindows | Where-Object { $_.Id -eq $pidValue -and $_.Enabled })
            if ($null -eq $match) { $match = $allWindows | Where-Object { [long]$_.MainWindowHandle -eq $long } | Select-Object -First 1 }
        }
        if ($null -eq $match) { throw "appNotFound(`"$query`")" }
    } else {
        $match = Get-TaskbarWindows $windows | Where-Object { $_.TaskbarName -ieq $normalized } | Select-Object -First 1
    }
    if ($null -eq $match -and -not $isPid) {
        foreach ($test in @(
            { $_.ProcessName -ieq $processQuery },
            { $_.MainWindowTitle -ieq $normalized },
            { ([string]$_.MainWindowTitle).IndexOf($normalized, [StringComparison]::OrdinalIgnoreCase) -ge 0 })) {
            $match = Select-AppWindow @($windows | Where-Object $test)
            if ($null -ne $match) { break }
        }
    }
    if ($null -ne $match) {
        if ($SkipModal) { return $match }
        return (Resolve-ModalWindow $match)
    }

    if (-not $NoLaunch -and -not (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_STRICT_BACKGROUND") -and (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH")) {
        try {
            $started = Start-Process -FilePath $normalized -PassThru
            for ($i = 0; $i -lt 20; $i++) {
                Start-Sleep -Milliseconds 250
                $candidate = Get-AppWindows | Where-Object { $_.Id -eq $started.Id } | Select-Object -First 1
                if ($null -ne $candidate) {
                    return (Resolve-ModalWindow $candidate)
                }
            }
        } catch {
        }
    }

    throw "appNotFound(`"$query`")"
}

function Test-TaskbarClass([string]$className) {
    return $className -eq "Shell_TrayWnd" -or $className -eq "Shell_SecondaryTrayWnd"
}

# A process can own several visible top-level windows, and the topmost is often a 1x1 helper (explorer has many).
# Prefer the topmost window that can be captured; fall back to the topmost so element actions still resolve.
function Select-UsableWindow($windowList) {
    if ($windowList.Count -eq 0) { return $null }
    foreach ($candidate in $windowList) {
        if ($null -ne (Get-CapturableWindowFrame ([IntPtr]$candidate.MainWindowHandle))) { return $candidate }
    }
    return (Select-OrdinaryWindow $windowList)
}

# With no capturable window (the main one minimized, cloaked or still starting), a minimized or full-size window
# before a helper smaller than a screenshot allows (a Tauri/WebView2 app's 16x16 singleton window), else the topmost.
function Select-OrdinaryWindow($windowList) {
    foreach ($candidate in $windowList) {
        if (-not (Test-TaskbarClass $candidate.WindowClass) -and -not (Test-DegenerateWindow ([IntPtr]$candidate.MainWindowHandle))) { return $candidate }
    }
    return $windowList[0]
}

function Test-DegenerateWindow([IntPtr]$hwnd) {
    if ([OCUWin32]::IsIconic($hwnd)) { return $false }
    $frame = Get-WindowRectFrame $hwnd
    return $null -eq $frame -or $frame.width -lt $MinimumScreenshotDimension -or $frame.height -lt $MinimumScreenshotDimension
}

# An app's window for a name or title match: its topmost capturable ordinary window, else its primary taskbar,
# else another taskbar (explorer with no File Explorer window open; the always-on-top taskbars would otherwise shadow
# File Explorer), else the topmost.
function Select-AppWindow($windowList) {
    if ($windowList.Count -eq 0) { return $null }
    foreach ($group in @(
        @($windowList | Where-Object { -not (Test-TaskbarClass $_.WindowClass) }),
        @($windowList | Where-Object { $_.WindowClass -eq "Shell_TrayWnd" }),
        @($windowList | Where-Object { $_.WindowClass -eq "Shell_SecondaryTrayWnd" }))) {
        foreach ($candidate in $group) {
            if ($null -ne (Get-CapturableWindowFrame ([IntPtr]$candidate.MainWindowHandle))) { return $candidate }
        }
    }
    return (Select-OrdinaryWindow $windowList)
}

# The taskbars as app windows named "Taskbar" (the primary, Shell_TrayWnd) and "Taskbar 2", "Taskbar 3", ... for
# the other monitors' on-screen taskbars, left to right.
function Get-TaskbarWindows($windows) {
    $primary = @($windows | Where-Object { $_.WindowClass -eq "Shell_TrayWnd" } | Select-Object -First 1)
    $secondary = @($windows | Where-Object { $_.WindowClass -eq "Shell_SecondaryTrayWnd" } | ForEach-Object {
        $frame = Get-CapturableWindowFrame ([IntPtr]$_.MainWindowHandle)
        if ($null -ne $frame) { [pscustomobject]@{ Window = $_; X = $frame.x; Y = $frame.y } }
    } | Sort-Object X, Y | ForEach-Object { $_.Window })
    $number = 1
    foreach ($window in @($primary) + @($secondary)) {
        if ($null -eq $window) { continue }
        $name = if ($number -eq 1) { "Taskbar" } else { "Taskbar $number" }
        $window | Add-Member -NotePropertyName TaskbarName -NotePropertyValue $name -Force
        $window.MainWindowTitle = $name
        $window
        $number++
    }
}

# Follow disabled owners through nested modal dialogs. A cross-process hop
# requires a unique, directly owned standard dialog on this desktop.
function Resolve-ModalWindow($match) {
    if ($match.Enabled) { return $match }
    $root = $match
    $seen = @{}
    $windows = @(Get-AppWindows -IncludeOwned)
    for ($depth = 0; -not $match.Enabled; $depth++) {
        $key = [long]$match.MainWindowHandle
        if ($depth -ge 32 -or $seen.ContainsKey($key)) { throw "Modal window chain changed; observe the app again." }
        $seen[$key] = $true
        $children = @($windows | Where-Object { $_.Owner -eq $key })
        $dialog = $children | Where-Object Id -eq $match.Id | Select-Object -First 1
        if ($null -eq $dialog -and $match.Id -eq $root.Id) {
            $standardDialogs = @($children | Where-Object { $_.WindowClass -eq "#32770" -and -not $_.Hosted })
            if ($standardDialogs.Count -eq 1) { $dialog = $standardDialogs[0] }
        }
        if ($null -eq $dialog) { break }
        $match = $dialog
    }
    if ($match.Id -ne $root.Id) {
        $match | Add-Member -NotePropertyName ModalOwner -NotePropertyValue $root -Force
    }
    return $match
}

# The apps' windows as (process, window) records, topmost first: every visible top-level window without an owner.
# Process.MainWindowHandle names one window per process and misses UWP apps, whose window belongs to
# ApplicationFrameHost.exe, so another app's title could match that frame instead.
function Get-AppWindows([switch]$IncludeOwned) {
    $names = @{}
    foreach ($process in (Get-Process)) {
        $names[[uint32]$process.Id] = $process.ProcessName
    }
    foreach ($window in [OCUWin32]::TopLevelWindows()) {
        if ((-not $IncludeOwned -and $window.Owner -ne [IntPtr]::Zero) -or -not $names.ContainsKey($window.ProcessId)) {
            continue
        }
        [pscustomobject]@{
            ProcessName = $names[$window.ProcessId]
            Id = [int]$window.ProcessId
            MainWindowHandle = $window.Handle
            MainWindowTitle = $window.Title
            Enabled = $window.Enabled
            Hosted = [bool]$window.Hosted
            HostProcessId = [int]$window.HostProcessId
            ContentWindowHandle = [long]$window.ContentHandle
            WindowClass = $window.ClassName
            Owner = [long]$window.Owner
            Style = [uint32]$window.Style
            ExStyle = [uint32]$window.ExStyle
        }
    }
}

# Resolve the app independently so a title on another process cannot claim its name.
function Resolve-WindowById([string]$query, [long]$windowId) {
    $window = Get-AppWindows -IncludeOwned | Where-Object { [long]$_.MainWindowHandle -eq $windowId } | Select-Object -First 1
    if ($null -eq $window) { throw "windowNotFound($windowId): the window is closed or hidden. Run list_windows again." }
    $app = Resolve-App $query -NoLaunch -SkipModal
    if ($window.Id -eq $app.Id) { return $window }
    $modal = Resolve-ModalWindow $app
    if ([long]$modal.MainWindowHandle -eq $windowId -and $modal.Id -eq $window.Id) { return $modal }
    throw "Window $windowId belongs to $($window.ProcessName) (pid $($window.Id)), not '$query'."
}

# Windows the user just opened over an app: its menus, dropdown lists, tool windows and other popups. They are
# separate top-level windows, so the app's own UI Automation tree does not contain them.
function Test-PopupWindow($window) {
    $WS_POPUP = [uint32]2147483648; $WS_EX_TOOLWINDOW = [uint32]0x80; $WS_EX_TOPMOST = [uint32]0x8; $WS_EX_NOACTIVATE = [uint32]0x08000000
    # Tooltips, shadows, input-method windows, the desktop and the taskbars are popup-styled but are not popups.
    if ($window.WindowClass -in @("tooltips_class32", "SysShadow", "IME", "MSCTFIME UI", "Progman", "WorkerW") -or (Test-TaskbarClass $window.WindowClass)) { return $false }
    if ($window.WindowClass -in @("#32768", "ComboLBox")) { return $true }
    if (([uint32]$window.Style -band $WS_POPUP) -eq 0) { return $false }
    return ($window.Owner -ne 0) -or (([uint32]$window.ExStyle -band ($WS_EX_TOOLWINDOW -bor $WS_EX_TOPMOST -bor $WS_EX_NOACTIVATE)) -ne 0)
}

# A popup is usable when it is visible, not cloaked, on screen and at least 20 px each way. Menus are often
# below the screenshot area minimum that applies to app windows.
function Get-VisiblePopupFrame([IntPtr]$hwnd) {
    if ($hwnd -eq [IntPtr]::Zero -or -not [OCUWin32]::IsWindowVisible($hwnd) -or [OCUWin32]::IsIconic($hwnd)) { return $null }
    try {
        [int]$cloaked = 0
        if ([OCUWin32]::DwmGetWindowAttribute($hwnd, 14, [ref]$cloaked, 4) -ne 0 -or $cloaked -ne 0) { return $null }
    } catch { return $null }
    $frame = Get-WindowRectFrame $hwnd
    if ($null -eq $frame -or $frame.width -lt 20 -or $frame.height -lt 20 -or -not (Test-FrameIntersectsVirtualScreen $frame)) { return $null }
    return $frame
}

function Test-PopupOwner($window, [long]$targetHandle, $windowsByHandle) {
    $owner = $window.Owner
    for ($depth = 0; $owner -ne 0 -and $depth -lt 16; $depth++) {
        if ($owner -eq $targetHandle) { return $true }
        $parent = $windowsByHandle[$owner]
        if ($null -eq $parent -or $parent.Id -ne $window.Id) { return $false }
        $owner = $parent.Owner
    }
    return $false
}

function Get-PopupWindows($process) {
    $targetHandle = [long]$process.MainWindowHandle
    $windows = @(Get-AppWindows -IncludeOwned | Where-Object { $_.Id -eq $process.Id })
    $windowsByHandle = @{}
    foreach ($window in $windows) { $windowsByHandle[[long]$window.MainWindowHandle] = $window }
    return @($windows | Where-Object {
        [long]$_.MainWindowHandle -ne $targetHandle -and (Test-PopupWindow $_) -and
            (Test-PopupOwner $_ $targetHandle $windowsByHandle) -and
            $null -ne (Get-VisiblePopupFrame ([IntPtr]$_.MainWindowHandle))
    } | Select-Object -First 6)
}

function List-Windows([string]$query) {
    $entries = New-Object System.Collections.Generic.List[object]
    $app = Resolve-App $query -NoLaunch -SkipModal
    $modal = Resolve-ModalWindow $app
    $windows = @(Get-AppWindows -IncludeOwned)
    $taskbars = @{}
    foreach ($taskbar in @(Get-TaskbarWindows @($windows | Where-Object { $_.Owner -eq 0 }))) {
        $taskbars[[long]$taskbar.MainWindowHandle] = $taskbar.TaskbarName
    }
    foreach ($window in $windows) {
        if ($window.Id -ne $app.Id -and
            ($window.Id -ne $modal.Id -or $window.MainWindowHandle -ne $modal.MainWindowHandle)) { continue }
        $isPopup = Test-PopupWindow $window
        $handle = [long]$window.MainWindowHandle
        $frame = if ($isPopup) { Get-VisiblePopupFrame ([IntPtr]$handle) } else { Get-CapturableWindowFrame ([IntPtr]$handle) }
        if ($null -eq $frame) { continue }
        $kind = if ($taskbars.ContainsKey($handle)) { "taskbar" } elseif ($isPopup) { "popup" } elseif ($window.Owner -ne 0) { "owned" } else { "window" }
        $entries.Add([ordered]@{
            window_id = $handle
            title = (Limit-Text $window.MainWindowTitle 120)
            pid = [int]$window.Id
            kind = $kind
            class = [string]$window.WindowClass
            owner_window_id = [long]$window.Owner
            enabled = [bool]$window.Enabled
            bounds = @{ x = $frame.x; y = $frame.y; w = $frame.width; h = $frame.height }
        })
    }
    return (@{ windows = @($entries.ToArray()) } | ConvertTo-Json -Depth 5 -Compress)
}

# A window whose thread has stopped pumping messages holds every UI Automation call and SendMessage made on it, so
# each call would run into the bridge timeout. Two unanswered probes tell a hung window from one busy for a moment.
function Assert-WindowResponds([IntPtr]$hwnd, [string]$name) {
    if ([OCUWin32]::IsHung($hwnd, $HangProbeTimeoutMs) -and [OCUWin32]::IsHung($hwnd, $HangProbeTimeoutMs)) {
        throw "$name is not responding: its window did not answer within $(2 * $HangProbeTimeoutMs / 1000) s. Try again once it responds."
    }
}

function Get-MainElement($process) {
    if ($process.MainWindowHandle -ne 0) {
        Assert-WindowResponds ([IntPtr]$process.MainWindowHandle) $process.ProcessName
        if ($process.Hosted) { Assert-WindowResponds ([IntPtr]$process.ContentWindowHandle) $process.ProcessName }
        return [Windows.Automation.AutomationElement]::FromHandle([IntPtr]$process.MainWindowHandle)
    }
    $condition = New-Object Windows.Automation.PropertyCondition ([Windows.Automation.AutomationElement]::ProcessIdProperty), $process.Id
    $children = [Windows.Automation.AutomationElement]::RootElement.FindAll([Windows.Automation.TreeScope]::Children, $condition)
    if ($children.Count -gt 0) {
        return $children.Item(0)
    }
    throw "No top-level UI Automation window is available for $($process.ProcessName). Run the Windows runtime in the signed-in desktop session."
}

function Get-WindowBounds($process, $element) {
    $hwnd = [IntPtr]$process.MainWindowHandle
    return Get-CapturableWindowFrame $hwnd
}

function Get-PatternNames($element) {
    $names = New-Object System.Collections.Generic.List[string]
    foreach ($pattern in $element.GetSupportedPatterns()) {
        $programmatic = $pattern.ProgrammaticName
        if ($programmatic -like "InvokePatternIdentifiers.Pattern") { $names.Add("Invoke") }
        elseif ($programmatic -like "TogglePatternIdentifiers.Pattern") { $names.Add("Toggle") }
        elseif ($programmatic -like "SelectionItemPatternIdentifiers.Pattern") { $names.Add("Select") }
        elseif ($programmatic -like "ExpandCollapsePatternIdentifiers.Pattern") {
            try {
                $state = $element.GetCurrentPattern([Windows.Automation.ExpandCollapsePattern]::Pattern).Current.ExpandCollapseState
                if ($state -eq [Windows.Automation.ExpandCollapseState]::Collapsed) { $names.Add("Expand") }
                elseif ($state -eq [Windows.Automation.ExpandCollapseState]::Expanded) { $names.Add("Collapse") }
            } catch {
                $names.Add("Expand")
                $names.Add("Collapse")
            }
        }
        elseif ($programmatic -like "ScrollItemPatternIdentifiers.Pattern") { $names.Add("ScrollIntoView") }
        elseif ($programmatic -like "ScrollPatternIdentifiers.Pattern") { $names.Add("Scroll") }
        elseif ($programmatic -like "ValuePatternIdentifiers.Pattern") { $names.Add("SetValue") }
    }
    if ($names.Count -gt 0) {
        return @($names | Select-Object -Unique)
    }
    return @()
}

function Get-ElementString($element, [string]$propertyName) {
    try {
        $value = $element.Current.$propertyName
        if ($null -eq $value) {
            return ""
        }
        return [string]$value
    } catch {
        return ""
    }
}

function Get-ElementInt64($element, [string]$propertyName) {
    try {
        return [int64]$element.Current.$propertyName
    } catch {
        return 0
    }
}

function Get-ElementControlTypeName($element) {
    try {
        $controlType = $element.Current.ControlType
        if ($null -eq $controlType) {
            return ""
        }
        return [string]$controlType.ProgrammaticName
    } catch {
        return ""
    }
}

function Resolve-TextLimit($Value) {
    if ($null -eq $Value) {
        return $script:DefaultTextLimit
    }
    if ($Value -is [string] -and $Value.Trim().ToLowerInvariant() -eq "max") {
        return $null
    }
    if ($Value -is [bool]) {
        return $script:DefaultTextLimit
    }
    try {
        $integer = [int]$Value
        if ($integer -gt 0) {
            return $integer
        }
    } catch {
    }
    return $script:DefaultTextLimit
}

function Limit-Text([string]$Text, $TextLimit = $script:DefaultTextLimit) {
    if ($null -eq $Text) {
        return ""
    }
    if ($null -eq $TextLimit) {
        return $Text
    }
    $effectiveTextLimit = [int]$TextLimit
    if ($Text.Length -gt $effectiveTextLimit) {
        return $Text.Substring(0, $effectiveTextLimit) + "..."
    }
    return $Text
}

# Unknown password status is not permission to read a potentially sensitive value.
function Test-PasswordElement($element) {
    try { return ($element.Current.IsPassword -ne $false) } catch { return $true }
}

function Get-ElementValue($element, $TextLimit = $script:DefaultTextLimit) {
    if (Test-PasswordElement $element) { return "" }
    try {
        $valuePattern = $element.GetCurrentPattern([Windows.Automation.ValuePattern]::Pattern)
        $value = $valuePattern.Current.Value
        if ($null -eq $value) {
            return ""
        }
        $text = [string]$value
        return Limit-Text $text $TextLimit
    } catch {
        return ""
    }
}

function Get-NameDigest([string]$name) {
    $hash = [Security.Cryptography.SHA256]::Create()
    try { [Convert]::ToBase64String($hash.ComputeHash([Text.Encoding]::UTF8.GetBytes($name))) }
    finally { $hash.Dispose() }
}

function Get-ElementRecord($element, [int]$index, $windowBounds, $TextLimit = $script:DefaultTextLimit) {
    $frame = Get-ElementFrame $element $windowBounds
    $fullName = Get-ElementString $element "Name"
    $runtimeId = @()
    try { $runtimeId = @($element.GetRuntimeId()) } catch {}
    [pscustomobject]@{
        index = $index
        runtimeId = $runtimeId
        automationId = Get-ElementString $element "AutomationId"
        name = Limit-Text $fullName $TextLimit
        nameDigest = Get-NameDigest $fullName
        controlType = Get-ElementControlTypeName $element
        localizedControlType = Get-ElementString $element "LocalizedControlType"
        className = Get-ElementString $element "ClassName"
        value = Get-ElementValue $element $TextLimit
        nativeWindowHandle = Get-ElementInt64 $element "NativeWindowHandle"
        frame = $frame
        actions = @(Get-PatternNames $element)
    }
}

function Get-ElementTitle($record) {
    if (-not [string]::IsNullOrWhiteSpace($record.name)) {
        return $record.name
    }
    if (-not [string]::IsNullOrWhiteSpace($record.automationId)) {
        return "ID: $($record.automationId)"
    }
    return ""
}

# This cache lives only for one snapshot. Action targets are still resolved afresh.
function New-TreeCacheRequest {
    $cache = New-Object Windows.Automation.CacheRequest
    $cache.TreeScope = [Windows.Automation.TreeScope]::Element
    $cache.TreeFilter = [Windows.Automation.Condition]::TrueCondition
    foreach ($name in @('ControlType', 'IsPassword', 'IsOffscreen', 'BoundingRectangle', 'AutomationId', 'Name', 'LocalizedControlType', 'ClassName', 'NativeWindowHandle',
        'IsInvokePatternAvailable', 'IsTogglePatternAvailable', 'IsSelectionItemPatternAvailable', 'IsExpandCollapsePatternAvailable',
        'IsScrollItemPatternAvailable', 'IsScrollPatternAvailable', 'IsValuePatternAvailable')) {
        $cache.Add([Windows.Automation.AutomationElement]::($name + 'Property'))
    }
    $cache.Add([Windows.Automation.ExpandCollapsePattern]::ExpandCollapseStateProperty)
    return $cache
}

function Get-TreeRecord($element, [int]$index, $windowBounds, $TextLimit) {
    try {
        $info = $element.Cached
        $rect = $info.BoundingRectangle
        $frame = $null
        if (-not $rect.IsEmpty -and $rect.Width -gt 0 -and $rect.Height -gt 0) {
            $frame = if ($null -eq $windowBounds) { New-Frame $rect.X $rect.Y $rect.Width $rect.Height }
                     else { New-Frame ($rect.X - $windowBounds.x) ($rect.Y - $windowBounds.y) $rect.Width $rect.Height }
        }
        $actions = New-Object System.Collections.Generic.List[string]
        foreach ($pair in @(@('Invoke', 'Invoke'), @('Toggle', 'Toggle'), @('SelectionItem', 'Select'),
            @('ScrollItem', 'ScrollIntoView'), @('Scroll', 'Scroll'), @('Value', 'SetValue'))) {
            if ($element.GetCachedPropertyValue([Windows.Automation.AutomationElement]::('Is' + $pair[0] + 'PatternAvailableProperty'))) {
                $actions.Add($pair[1])
            }
        }
        if ($element.GetCachedPropertyValue([Windows.Automation.AutomationElement]::IsExpandCollapsePatternAvailableProperty)) {
            $state = $element.GetCachedPropertyValue([Windows.Automation.ExpandCollapsePattern]::ExpandCollapseStateProperty)
            if ($state -eq [Windows.Automation.ExpandCollapseState]::Collapsed) { $actions.Add('Expand') }
            elseif ($state -eq [Windows.Automation.ExpandCollapseState]::Expanded) { $actions.Add('Collapse') }
        }
        $value = ''
        if ($info.IsPassword -eq $false) {
            $value = Get-ElementValue $element $TextLimit
        }
        return [pscustomobject]@{
            index = $index
            runtimeId = @($element.GetCachedPropertyValue([Windows.Automation.AutomationElement]::RuntimeIdProperty))
            automationId = $info.AutomationId
            name = Limit-Text $info.Name $TextLimit
            nameDigest = Get-NameDigest $info.Name
            controlType = $info.ControlType.ProgrammaticName
            localizedControlType = $info.LocalizedControlType
            className = $info.ClassName
            value = $value
            nativeWindowHandle = [int64]$info.NativeWindowHandle
            frame = $frame
            actions = $actions.ToArray()
        }
    } catch {
        return Get-ElementRecord $element $index $windowBounds $TextLimit
    }
}

function Get-TreeChildren($node, [int]$limit) {
    if ($limit -le 0) {
        return [pscustomobject]@{ children = @(); truncated = ($null -ne [Windows.Automation.TreeWalker]::RawViewWalker.GetFirstChild($node)) }
    }
    $children = $node.FindAll([Windows.Automation.TreeScope]::Children, [Windows.Automation.Condition]::TrueCondition)
    $result = New-Object System.Collections.Generic.List[object]
    for ($i = 0; $i -lt [math]::Min($children.Count, $limit); $i++) { $result.Add($children.Item($i)) }
    [pscustomobject]@{ children = $result.ToArray(); truncated = ($children.Count -gt $limit) }
}

function Get-PrioritizedTree($root, [int]$MaxNodes, [int]$MaxDepth) {
    $queues = @(); $offsets = @(0, 0, 0, 0, 0)
    for ($i = 0; $i -lt 5; $i++) { $queues += ,(New-Object System.Collections.Generic.List[object]) }
    $seen = New-Object System.Collections.Generic.HashSet[string]
    $selected = New-Object System.Collections.Generic.List[object]
    $state = @{ scanned = 0; truncated = $false; limit = [math]::Max(64, [math]::Min($MaxNodes, 2500) * 4) }
    function Enqueue($node, [int]$depth, [string]$path, [bool]$inCollection) {
        if ($depth -gt $MaxDepth -or $state.scanned -ge $state.limit) { $state.truncated = $true; return }
        $state.scanned++
        if ($null -eq $node) { return }
        try { $runtime = (@($node.GetCachedPropertyValue([Windows.Automation.AutomationElement]::RuntimeIdProperty)) -join '.') }
        catch { try { $runtime = (@($node.GetRuntimeId()) -join '.') } catch { $runtime = $path } }
        if ([string]::IsNullOrWhiteSpace($runtime)) { $runtime = $path }
        if (-not $seen.Add($runtime)) { return }
        try { $role = $node.Cached.ControlType.ProgrammaticName } catch { $role = Get-ElementControlTypeName $node }
        if ([string]::IsNullOrWhiteSpace($role)) { $role = Get-ElementControlTypeName $node }
        $collection = $inCollection -or $role -in @('ControlType.List', 'ControlType.DataGrid', 'ControlType.Tree', 'ControlType.Table')
        $hidden = $false
        try {
            $info = $node.Cached
            if ($null -eq $info) { $info = $node.Current }
            $hidden = [bool]$info.IsOffscreen
        } catch { try { $hidden = [bool]$node.Current.IsOffscreen } catch { } }
        $control = $role -in @('ControlType.Button', 'ControlType.CheckBox', 'ControlType.RadioButton', 'ControlType.Edit', 'ControlType.ComboBox', 'ControlType.Slider', 'ControlType.Spinner', 'ControlType.Hyperlink')
        $rank = if ($hidden) { 4 } elseif ($collection) { if ($control) { 2 } else { 3 } } elseif ($control) { 0 } else { 1 }
        $queues[$rank].Add([pscustomobject]@{ node = $node; depth = $depth; path = $path; collection = $collection })
    }
    Enqueue $root 0 '' $false
    while ($selected.Count -lt $MaxNodes) {
        $rank = -1
        for ($i = 0; $i -lt 5; $i++) { if ($offsets[$i] -lt $queues[$i].Count) { $rank = $i; break } }
        if ($rank -lt 0) { break }
        $work = $queues[$rank][$offsets[$rank]]; $offsets[$rank]++
        $selected.Add($work)
        try {
            $remaining = if ($work.depth -ge $MaxDepth) { 0 } else { [math]::Max(0, $state.limit - $state.scanned) }
            $result = Get-TreeChildren $work.node $remaining
            if ($result.truncated) { $state.truncated = $true }
            for ($i = 0; $i -lt $result.children.Count; $i++) {
                Enqueue $result.children[$i] ($work.depth + 1) ($work.path + '/' + $i.ToString('D10')) $work.collection
            }
        } catch { $state.truncated = $true }
    }
    for ($i = 0; $i -lt 5; $i++) { if ($offsets[$i] -lt $queues[$i].Count) { $state.truncated = $true } }
    [pscustomobject]@{ nodes = @($selected | Sort-Object path); truncated = $state.truncated }
}

function Render-Tree($element, $windowBounds, $TextLimit = $script:DefaultTextLimit, [int]$MaxTreeNodes = $script:AccessibilityTreeMaxNodeCount, [int]$MaxTreeDepth = $script:AccessibilityTreeMaxDepth, [int]$StartIndex = 0) {
    $records = New-Object System.Collections.Generic.List[object]
    $lines = New-Object System.Collections.Generic.List[string]
    $paths = New-Object System.Collections.Generic.List[string]
    $effectiveMaxTreeNodes = if ($MaxTreeNodes -gt 0) { $MaxTreeNodes } else { $script:AccessibilityTreeMaxNodeCount }
    $effectiveMaxTreeDepth = if ($MaxTreeDepth -gt 0) { $MaxTreeDepth } else { $script:AccessibilityTreeMaxDepth }
    $cache = New-TreeCacheRequest
    $scope = $cache.Activate()
    try {
        try { $element = $element.GetUpdatedCache($cache) } catch { }
        $plan = Get-PrioritizedTree $element $effectiveMaxTreeNodes $effectiveMaxTreeDepth
    } finally { $scope.Dispose() }
    foreach ($work in $plan.nodes) {
        $depth = $work.depth
        $index = $StartIndex + $records.Count
        $record = Get-TreeRecord $work.node $index $windowBounds $TextLimit
        $records.Add($record)
        $paths.Add([string]$work.path)
        $role = $record.localizedControlType
        if ([string]::IsNullOrWhiteSpace($role)) {
            $role = $record.controlType
        }
        $title = Get-ElementTitle $record
        $actionsSegment = ""
        if ($record.actions.Count -gt 0) {
            $actionsSegment = " Secondary Actions: " + ($record.actions -join ", ")
        }
        $valueSegment = ""
        if (-not [string]::IsNullOrWhiteSpace($record.value) -and $record.value -ne $title) {
            $safeValue = (($record.value -replace "`r", "\\r") -replace "`n", "\\n")
            $valueSegment = " Value: $safeValue"
        }
        $frameSegment = ""
        if ($null -ne $record.frame) {
            $frameSegment = " Frame: {{x: {0}, y: {1}, width: {2}, height: {3}}}" -f [int][math]::Round($record.frame.x), [int][math]::Round($record.frame.y), [int][math]::Round($record.frame.width), [int][math]::Round($record.frame.height)
        }
        $lines.Add(("`t" * ($depth + 1)) + "$index $role $title$valueSegment$actionsSegment$frameSegment")

    }
    if ($plan.truncated) {
        $lines.Add('[Accessibility tree truncated: prioritized visible controls; some nodes were omitted.]')
    }

    [pscustomobject]@{
        records = $records.ToArray()
        lines = $lines.ToArray()
        paths = $paths.ToArray()
    }
}

function Capture-WindowPngBase64($bounds, [IntPtr]$hwnd, $popups = @()) {
    if (-not (Test-CapturableFrame $bounds)) {
        return $null
    }
    $bitmap = $null
    $graphics = $null
    $stream = $null
    try {
        $bitmap = New-Object System.Drawing.Bitmap ([int][math]::Round($bounds.width)), ([int][math]::Round($bounds.height))
        $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
        Assert-CurrentWindowBounds $hwnd $bounds
        # PW_RENDERFULLCONTENT captures the requested HWND even when occluded.
        # Never substitute desktop pixels on failure: they may belong to another app.
        # The bridge process has a 30-second timeout for unresponsive renderers.
        $hdc = $graphics.GetHdc()
        try {
            if (-not [OCUWin32]::PrintWindow($hwnd, $hdc, 2)) { return $null }
        } finally { $graphics.ReleaseHdc($hdc) }
        Assert-CurrentWindowBounds $hwnd $bounds
        # Draw open popups (menus, dropdowns) where they sit over the window, bottom of the z-order first. Each is
        # captured from its own HWND, so pixels from unrelated windows are still never included.
        $popupList = @($popups)
        for ($i = $popupList.Count - 1; $i -ge 0; $i--) {
            $popupHwnd = [IntPtr]$popupList[$i].MainWindowHandle
            $popupFrame = Get-VisiblePopupFrame $popupHwnd
            if ($null -eq $popupFrame) { continue }
            $popupBitmap = New-Object System.Drawing.Bitmap ([int][math]::Round($popupFrame.width)), ([int][math]::Round($popupFrame.height))
            try {
                $popupGraphics = [System.Drawing.Graphics]::FromImage($popupBitmap)
                $popupHdc = $popupGraphics.GetHdc()
                $captured = $false
                try { $captured = [OCUWin32]::PrintWindow($popupHwnd, $popupHdc, 2) } finally { $popupGraphics.ReleaseHdc($popupHdc); $popupGraphics.Dispose() }
                if ($captured) { $graphics.DrawImage($popupBitmap, [float]($popupFrame.x - $bounds.x), [float]($popupFrame.y - $bounds.y)) }
            } finally { $popupBitmap.Dispose() }
        }
        $stream = New-Object System.IO.MemoryStream
        $bitmap.Save($stream, [System.Drawing.Imaging.ImageFormat]::Png)
        $bytes = $stream.ToArray()
        return [Convert]::ToBase64String($bytes)
    } catch {
        return $null
    } finally {
        if ($null -ne $graphics) { $graphics.Dispose() }
        if ($null -ne $bitmap) { $bitmap.Dispose() }
        if ($null -ne $stream) { $stream.Dispose() }
    }
}

# Terminals, password managers, Windows Security and sign-in prompts: blacked out of screen captures. Console windows
# can report the shell's pid rather than their host's, so they are recognised by window class as well as by process.
$RefusedWindowClasses = @{
    "ConsoleWindowClass" = "terminal"; "CASCADIA_HOSTING_WINDOW_CLASS" = "terminal"; "PseudoConsoleWindow" = "terminal"
    "mintty" = "terminal"; "PuTTY" = "terminal"; "VirtualConsoleClass" = "terminal"; "org.wezfurlong.wezterm" = "terminal"
    "Credential Dialog Xaml Host" = "sign-in prompt"
}
$RefusedProcessNames = [ordered]@{
    "terminal" = @("windowsterminal", "wt", "openconsole", "conhost", "mintty", "putty", "kitty", "alacritty", "wezterm-gui", "conemu", "conemu64", "tabby", "hyper", "warp", "termius")
    "password manager" = @("keepass", "keepassxc", "1password", "bitwarden", "dashlane", "lastpass", "enpass", "nordpass", "roboform", "keeper", "protonpass", "pwsafe", "passwordsafe")
    "Windows Security" = @("sechealthui", "securityhealthhost", "securityhealthsystray")
    "sign-in prompt" = @("credentialuibroker", "consent", "logonui")
}

function Get-RefusedWindowKind([string]$processName, [string]$className) {
    if ($RefusedWindowClasses.ContainsKey($className)) { return $RefusedWindowClasses[$className] }
    $name = ([string]$processName).ToLowerInvariant()
    foreach ($kind in $RefusedProcessNames.Keys) {
        if ($RefusedProcessNames[$kind] -contains $name) { return $kind }
    }
    return $null
}

# Monitors numbered like the taskbars: the primary first, then the others left to right, top to bottom.
function Get-Monitors {
    Add-Type -AssemblyName System.Windows.Forms
    $screens = @([System.Windows.Forms.Screen]::AllScreens)
    $ordered = @($screens | Where-Object { $_.Primary }) + @($screens | Where-Object { -not $_.Primary } | Sort-Object { $_.Bounds.X }, { $_.Bounds.Y })
    $number = 0
    foreach ($screen in $ordered) {
        $number++
        [pscustomobject]@{ number = $number; primary = [bool]$screen.Primary; frame = (New-Frame $screen.Bounds.X $screen.Bounds.Y $screen.Bounds.Width $screen.Bounds.Height) }
    }
}

# Paints over every refused window where it shows on screen, walking the z-order from the top so that windows in
# front of it stay visible. Layered and click-through windows may be transparent and never count as covering.
function Hide-RefusedWindows($graphics, $area) {
    $covered = New-Object System.Drawing.Region
    $covered.MakeEmpty()
    $brush = New-Object System.Drawing.SolidBrush ([System.Drawing.Color]::FromArgb(255, 24, 24, 24))
    $names = @{}
    $hidden = New-Object System.Collections.Generic.List[string]
    try {
        foreach ($window in [OCUWin32]::TopLevelWindows()) {
            $hwnd = $window.Handle
            if ([OCUWin32]::IsIconic($hwnd)) { continue }
            [int]$cloaked = 0
            try { [void][OCUWin32]::DwmGetWindowAttribute($hwnd, 14, [ref]$cloaked, 4) } catch { }
            if ($cloaked -ne 0) { continue }
            if (-not $names.ContainsKey($window.ProcessId)) {
                $names[$window.ProcessId] = try { (Get-Process -Id $window.ProcessId -ErrorAction Stop).ProcessName } catch { "" }
            }
            $kind = Get-RefusedWindowKind $names[$window.ProcessId] $window.ClassName
            if ($null -ne $kind) {
                $outer = Get-WindowRectFrame $hwnd
                if ($null -ne $outer -and $outer.width -gt 0 -and $outer.height -gt 0) {
                    $region = New-Object System.Drawing.Region (New-Object System.Drawing.Rectangle ([int]($outer.x - $area.x)), ([int]($outer.y - $area.y)), ([int]$outer.width), ([int]$outer.height))
                    $region.Exclude($covered)
                    if (-not $region.IsEmpty($graphics)) {
                        $graphics.FillRegion($brush, $region)
                        $hidden.Add($kind)
                    }
                    $region.Dispose()
                }
            }
            if (($window.ExStyle -band 0x80020) -ne 0) { continue }
            $rect = New-Object OCUWin32+RECT
            if ([OCUWin32]::VisibleFrame($hwnd, [ref]$rect) -and $rect.Right -gt $rect.Left -and $rect.Bottom -gt $rect.Top) {
                $covered.Union((New-Object System.Drawing.Rectangle ([int]($rect.Left - $area.x)), ([int]($rect.Top - $area.y)), ([int]($rect.Right - $rect.Left)), ([int]($rect.Bottom - $rect.Top))))
            }
        }
    } finally {
        $brush.Dispose()
        $covered.Dispose()
    }
    return ,$hidden.ToArray()
}

# Captures a screen area as shown, with refused windows painted over, scaled so the long side is at most $MaxSide
# (and, for small areas, at least $MinSide).
function Capture-ScreenArea($area, [int]$MaxSide, [int]$MinSide = 0) {
    $bitmap = $null; $graphics = $null; $scaled = $null; $stream = $null
    try {
        $bitmap = New-Object System.Drawing.Bitmap ([int]$area.width), ([int]$area.height)
        $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
        try {
            $graphics.CopyFromScreen([int]$area.x, [int]$area.y, 0, 0, $bitmap.Size, [System.Drawing.CopyPixelOperation]::SourceCopy)
        } catch {
            throw "The screen cannot be captured right now (it may be locked or showing a secure desktop)."
        }
        $hidden = Hide-RefusedWindows $graphics $area
        $long = [math]::Max($area.width, $area.height)
        $scale = 1.0
        if ($long -gt $MaxSide) { $scale = $MaxSide / $long }
        elseif ($MinSide -gt 0 -and $long -lt $MinSide) { $scale = [math]::Min(8.0, $MinSide / $long) }
        $image = $bitmap
        if ($scale -ne 1.0) {
            $scaled = New-Object System.Drawing.Bitmap ([int][math]::Max(1, [math]::Round($area.width * $scale))), ([int][math]::Max(1, [math]::Round($area.height * $scale)))
            $scaledGraphics = [System.Drawing.Graphics]::FromImage($scaled)
            try {
                $scaledGraphics.InterpolationMode = if ($scale -lt 1) { [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic } else { [System.Drawing.Drawing2D.InterpolationMode]::NearestNeighbor }
                $scaledGraphics.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::Half
                $scaledGraphics.DrawImage($bitmap, 0, 0, $scaled.Width, $scaled.Height)
            } finally { $scaledGraphics.Dispose() }
            $image = $scaled
        }
        $stream = New-Object System.IO.MemoryStream
        $image.Save($stream, [System.Drawing.Imaging.ImageFormat]::Png)
        return [pscustomobject]@{ png = [Convert]::ToBase64String($stream.ToArray()); width = $image.Width; height = $image.Height; scale = $scale; hidden = $hidden }
    } finally {
        foreach ($item in @($graphics, $scaled, $bitmap, $stream)) { if ($null -ne $item) { $item.Dispose() } }
    }
}

# Refused windows are never observed or controlled, whichever tool asks; this runs before any capture or input.
function Assert-AppNotRefused($process) {
    $className = [OCUWin32]::ClassName([IntPtr]$process.MainWindowHandle)
    $kind = Get-RefusedWindowKind ([string]$process.ProcessName) $className
    if ($null -ne $kind) {
        throw "open-computer-use never reads or controls terminals, password managers, Windows Security or sign-in prompts; this window ($($process.ProcessName), $className) is a $kind. Nothing was read or sent."
    }
}

function Get-HiddenWindowsText($hidden) {
    if (@($hidden).Count -eq 0) { return $null }
    $kinds = (@($hidden) | Sort-Object -Unique) -join ", "
    return "Blacked out: $(@($hidden).Count) window(s) of a protected kind ($kinds)."
}

function Invoke-ScreenCapture($operation) {
    $monitors = @(Get-Monitors)
    $number = [int]$operation.monitor
    if ($number -gt 0) {
        $monitor = @($monitors | Where-Object { $_.number -eq $number })
        if ($monitor.Count -ne 1) { throw "There is no monitor $number; this computer has $($monitors.Count)." }
        $area = $monitor[0].frame
        $label = "Monitor $number"
    } else {
        $area = Get-VirtualScreenFrame
        if ($null -eq $area) { throw "The screen size is unavailable." }
        $label = "All monitors"
    }
    $capture = Capture-ScreenArea $area 1600
    $lines = @(
        ("{0}: screen area {1},{2} {3}x{4}; image {5}x{6} (scale {7:0.###})." -f $label, $area.x, $area.y, $area.width, $area.height, $capture.width, $capture.height, $capture.scale),
        (($monitors | ForEach-Object { "Monitor $($_.number)$(if ($_.primary) { ' (primary)' }) at $($_.frame.x),$($_.frame.y) $($_.frame.width)x$($_.frame.height)" }) -join "; ")
    )
    $hiddenText = Get-HiddenWindowsText $capture.hidden
    if ($null -ne $hiddenText) { $lines += $hiddenText }
    $lines += "This image is for looking only: click, drag and hover take coordinates from a get_app_state screenshot. zoom shows part of this image in detail."
    return [pscustomobject]@{ ok = $true; text = ($lines -join "`n"); image = $capture.png; capture = [pscustomobject]@{ x = $area.x; y = $area.y; width = $area.width; height = $area.height; scale = $capture.scale } }
}

function Invoke-ScreenZoom($operation) {
    $requested = $operation.area
    $screen = Get-VirtualScreenFrame
    if ($null -eq $requested -or $null -eq $screen) { throw "zoom needs an area of the last screenshot." }
    $left = [math]::Max([double]$requested.x, $screen.x); $top = [math]::Max([double]$requested.y, $screen.y)
    $right = [math]::Min([double]$requested.x + [double]$requested.width, $screen.x + $screen.width)
    $bottom = [math]::Min([double]$requested.y + [double]$requested.height, $screen.y + $screen.height)
    if ($right - $left -lt 4 -or $bottom - $top -lt 4) { throw "The zoom area is off screen or smaller than 4 pixels." }
    $area = New-Frame ([int][math]::Floor($left)) ([int][math]::Floor($top)) ([int][math]::Ceiling($right - $left)) ([int][math]::Ceiling($bottom - $top))
    $capture = Capture-ScreenArea $area 1600 400
    $lines = @(("Zoom: screen area {0},{1} {2}x{3}; image {4}x{5} (scale {6:0.###})." -f $area.x, $area.y, $area.width, $area.height, $capture.width, $capture.height, $capture.scale))
    $hiddenText = Get-HiddenWindowsText $capture.hidden
    if ($null -ne $hiddenText) { $lines += $hiddenText }
    return [pscustomobject]@{ ok = $true; text = ($lines -join "`n"); image = $capture.png }
}

function Test-FocusInWindow($focused, $root) {
    if ($null -eq $root) { return $true }
    for ($depth = 0; $null -ne $focused -and $depth -lt 64; $depth++) {
        if ($root.Equals($focused)) { return $true }
        $focused = [Windows.Automation.TreeWalker]::RawViewWalker.GetParent($focused)
    }
    return $false
}

function Get-FocusedSummary($processId, $TextLimit = $script:DefaultTextLimit, $root = $null) {
    try {
        $focused = [Windows.Automation.AutomationElement]::FocusedElement
        if ($null -ne $focused -and $focused.Current.ProcessId -eq $processId -and (Test-FocusInWindow $focused $root)) {
            $role = $focused.Current.LocalizedControlType
            $name = Limit-Text $focused.Current.Name $TextLimit
            if ([string]::IsNullOrWhiteSpace($name)) {
                return $role
            }
            return "$role $name"
        }
    } catch {
    }
    return $null
}

# Three states: false is a known non-Chromium window; null means classification
# failed. Unknown windows omit optional selected text instead of probing a risky provider.
function Test-ChromiumWindow($processId) {
    try {
        $process = Get-Process -Id $processId -ErrorAction Stop
        $className = [OCUWin32]::WindowClass($process.MainWindowHandle, [uint32]$processId)
        if ([string]::IsNullOrEmpty($className)) { return $null }
        return $className -like "Chrome_*"
    } catch { return $null }
}

function Read-SafeSelectedText($focused, $TextLimit) {
    if (Test-PasswordElement $focused) { return $null }
    # Embedded Chromium controls can live under a non-Chromium host HWND.
    if ($focused.Current.FrameworkId -eq 'Chrome' -or $focused.Current.ClassName -like 'Chrome_*') { return $null }
    $textPattern = $focused.GetCurrentPattern([Windows.Automation.TextPattern]::Pattern)
    $selection = $textPattern.GetSelection()
    if ($selection.Count -gt 0) {
        $maxLength = if ($null -eq $TextLimit) { -1 } else { [int]$TextLimit + 1 }
        return Limit-Text ($selection.Item(0).GetText($maxLength)) $TextLimit
    }
    return $null
}

function Get-SelectedText($processId, $TextLimit = $script:DefaultTextLimit, $root = $null) {
    # Chromium and Electron UIA providers raise an uncatchable AccessViolationException
    # inside TextPatternRange.GetText, which terminates the PowerShell runspace and
    # fails every observation/action for that app. Skip the selection read for them.
    if ((Test-ChromiumWindow $processId) -ne $false) {
        return $null
    }
    try {
        $focused = [Windows.Automation.AutomationElement]::FocusedElement
        if ($null -eq $focused -or $focused.Current.ProcessId -ne $processId -or -not (Test-FocusInWindow $focused $root)) {
            return $null
        }
        return Read-SafeSelectedText $focused $TextLimit
    } catch {
    }
    return $null
}

function Resolve-ObservationOptions($operation) {
    $values = @{ include_ax = $true; include_screenshot = $true }
    foreach ($key in @("include_ax", "include_screenshot")) {
        $property = $operation.PSObject.Properties[$key]
        if ($null -ne $property) {
            if ($property.Value -isnot [bool]) { throw "$key must be a boolean" }
            $values[$key] = $property.Value
        }
    }
    if (-not $values.include_ax -and -not $values.include_screenshot) {
        throw "At least one of include_ax or include_screenshot must be true"
    }
    return [pscustomobject]$values
}

function Build-Snapshot([string]$query, $TextLimit = $script:DefaultTextLimit, [int]$MaxTreeNodes = $script:AccessibilityTreeMaxNodeCount, [int]$MaxTreeDepth = $script:AccessibilityTreeMaxDepth, [bool]$IncludeAX = $true, [bool]$IncludeScreenshot = $true, [long]$WindowId = 0, [switch]$FallBackToApp) {
    if (-not $IncludeAX -and -not $IncludeScreenshot) {
        throw "At least one of include_ax or include_screenshot must be true"
    }
    $process = $null
    if ($WindowId -gt 0) {
        try { $process = Resolve-WindowById $query $WindowId }
        catch { if (-not $FallBackToApp -or $_.Exception.Message -notmatch '^windowNotFound') { throw } }
    }
    $windowBound = $null -ne $process
    if (-not $windowBound) { $process = Resolve-App $query }
    Assert-AppNotRefused $process
    $element = Get-MainElement $process
    $bounds = Get-WindowBounds $process $element
    $rendered = @{ lines = @(); records = @() }
    $focus = $null
    $selection = $null
    $image = $null
    $popups = @(Get-PopupWindows $process)
    if ($IncludeAX) {
        $nodeBudget = if ($MaxTreeNodes -gt 0) { $MaxTreeNodes } else { $script:AccessibilityTreeMaxNodeCount }
        # Popups are small and are what the user just opened, so they keep a share of the node budget.
        $popupReserve = if ($popups.Count -gt 0) { [int][math]::Min(300, [math]::Floor($nodeBudget / 4)) } else { 0 }
        $rendered = Render-Tree $element $bounds $TextLimit ([math]::Max(1, $nodeBudget - $popupReserve)) $MaxTreeDepth
        $records = New-Object System.Collections.Generic.List[object]
        $lines = New-Object System.Collections.Generic.List[string]
        foreach ($record in $rendered.records) { $records.Add($record) }
        foreach ($line in $rendered.lines) { $lines.Add($line) }
        $mainPaths = @($rendered.paths)
        foreach ($popup in $popups) {
            # UI Automation already lists owned popups (WPF menus, for example) under their owner. Tag that subtree
            # with the popup's HWND so actions reach it, instead of rendering it twice.
            $rootIndex = -1
            for ($i = 0; $i -lt $rendered.records.Count; $i++) {
                if ([long]$rendered.records[$i].nativeWindowHandle -eq [long]$popup.MainWindowHandle) { $rootIndex = $i; break }
            }
            if ($rootIndex -ge 0) {
                $rootPath = $mainPaths[$rootIndex]
                for ($i = 0; $i -lt $rendered.records.Count; $i++) {
                    if ($i -eq $rootIndex -or $mainPaths[$i].StartsWith($rootPath + '/')) {
                        $rendered.records[$i] | Add-Member -NotePropertyName windowHandle -NotePropertyValue ([long]$popup.MainWindowHandle) -Force
                    }
                }
                continue
            }
            $remaining = $nodeBudget - $records.Count
            if ($remaining -le 0) { $lines.Add('[Popup windows omitted: the node budget is spent.]'); break }
            $popupHwnd = [IntPtr]$popup.MainWindowHandle
            $popupFrame = Get-VisiblePopupFrame $popupHwnd
            if ($null -eq $popupFrame) { continue }
            $label = if ([string]::IsNullOrWhiteSpace($popup.MainWindowTitle)) { $popup.WindowClass } else { Limit-Text $popup.MainWindowTitle $TextLimit }
            $lines.Add(("Popup window {0} ({1}) Frame: {{x: {2}, y: {3}, width: {4}, height: {5}}}" -f [long]$popupHwnd, $label,
                [int][math]::Round($popupFrame.x - $bounds.x), [int][math]::Round($popupFrame.y - $bounds.y), [int][math]::Round($popupFrame.width), [int][math]::Round($popupFrame.height)))
            try {
                Assert-WindowResponds $popupHwnd $process.ProcessName
                $popupTree = Render-Tree ([Windows.Automation.AutomationElement]::FromHandle($popupHwnd)) $bounds $TextLimit $remaining $MaxTreeDepth $records.Count
                foreach ($record in $popupTree.records) {
                    $record | Add-Member -NotePropertyName windowHandle -NotePropertyValue ([long]$popupHwnd) -Force
                    $records.Add($record)
                }
                foreach ($line in $popupTree.lines) { $lines.Add($line) }
            } catch {
                $lines.Add("[Popup window $([long]$popupHwnd) could not be read: $($_.Exception.Message)]")
            }
        }
        $rendered = @{ lines = $lines.ToArray(); records = $records.ToArray() }
        $focusRoot = if ($windowBound) { $element } else { $null }
        $focus = Get-FocusedSummary $process.Id $TextLimit $focusRoot
        $selection = Get-SelectedText $process.Id $TextLimit $focusRoot
    }
    if ($IncludeScreenshot) { $image = Capture-WindowPngBase64 $bounds ([IntPtr]$process.MainWindowHandle) $popups }
    [pscustomobject]@{
        app = [pscustomobject]@{
            name = $process.ProcessName
            bundleIdentifier = $process.ProcessName
            pid = [int]$process.Id
        }
        windowHandle = [long]$process.MainWindowHandle
        windowBound = $windowBound
        windowTitle = Limit-Text $process.MainWindowTitle $TextLimit
        windowBounds = $bounds
        screenshotPngBase64 = $image
        treeLines = @($rendered.lines)
        focusedSummary = $focus
        selectedText = $selection
        elements = @($rendered.records)
    }
}

function List-Apps {
    $lines = New-Object System.Collections.Generic.List[string]
    $windows = @(Get-AppWindows)
    # Each app with the window Resolve-App picks for it: its topmost capturable window, taskbars aside.
    $apps = @($windows | Where-Object { -not (Test-TaskbarClass $_.WindowClass) } | Group-Object Id | ForEach-Object { Select-UsableWindow @($_.Group) })
    foreach ($process in ($apps | Sort-Object ProcessName, Id)) {
        if ($null -eq (Get-CapturableWindowFrame ([IntPtr]$process.MainWindowHandle))) {
            continue
        }
        $title = $process.MainWindowTitle
        if ([string]::IsNullOrWhiteSpace($title)) {
            $title = "untitled"
        }
        $lines.Add(("{0} -- {1} [running, pid={2}, window={3}]" -f $process.ProcessName, $process.ProcessName, $process.Id, $title))
    }
    foreach ($taskbar in @(Get-TaskbarWindows $windows)) {
        $frame = Get-CapturableWindowFrame ([IntPtr]$taskbar.MainWindowHandle)
        if ($null -eq $frame) { continue }
        $lines.Add(("{0} -- {1} [running, pid={2}, window={0} at {3},{4} {5}x{6}]" -f $taskbar.TaskbarName, $taskbar.ProcessName, $taskbar.Id, $frame.x, $frame.y, $frame.width, $frame.height))
    }
    return ($lines -join "`n")
}

function Same-RuntimeId($left, $right) {
    if ($null -eq $left -or $null -eq $right -or $left.Count -ne $right.Count) {
        return $false
    }
    for ($i = 0; $i -lt $left.Count; $i++) {
        if ([int]$left[$i] -ne [int]$right[$i]) {
            return $false
        }
    }
    return $true
}

function Get-AllElements($root) {
    $items = New-Object System.Collections.Generic.List[object]
    $items.Add($root)
    try {
        $descendants = $root.FindAll([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.Condition]::TrueCondition)
        for ($i = 0; $i -lt $descendants.Count; $i++) {
            $items.Add($descendants.Item($i))
        }
    } catch {
    }
    return $items.ToArray()
}

function Find-Element($process, $record) {
    if ($null -eq $record) { return $null }
    $root = $null
    if ($null -ne $record.windowHandle -and [long]$record.windowHandle -gt 0 -and [long]$record.windowHandle -ne [long]$process.MainWindowHandle) {
        $popup = @(Get-PopupWindows $process | Where-Object { [long]$_.MainWindowHandle -eq [long]$record.windowHandle })
        if ($popup.Count -eq 0) { throw "The popup window holding element $($record.index) closed. Run get_app_state again before acting; nothing was sent." }
        $root = [Windows.Automation.AutomationElement]::FromHandle([IntPtr][long]$record.windowHandle)
    } else {
        $root = Get-MainElement $process
    }
    foreach ($element in (Get-AllElements $root)) {
        try {
            if (-not (Same-RuntimeId @($element.GetRuntimeId()) @($record.runtimeId))) { continue }
            $current = $element.Current
            if ($current.ControlType.ProgrammaticName -ceq $record.controlType -and
                ([string]$current.AutomationId) -ceq ([string]$record.automationId) -and
                -not [string]::IsNullOrEmpty($record.nameDigest) -and
                (Get-NameDigest $current.Name) -ceq $record.nameDigest) {
                return $element
            }
        } catch { }
    }
    throw "Element $($record.index) changed or is no longer available. Run get_app_state again before acting; nothing was sent."
}

function Invoke-VerifiedSetValue($pattern, [string]$value) {
    if ($pattern.Current.IsReadOnly) { throw "Cannot set a value for an element that is not settable" }
    $pattern.SetValue($value)
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ($true) {
        $matched = $false
        try { $matched = [string]::Equals($pattern.Current.Value, $value, [StringComparison]::Ordinal) } catch { }
        if ($matched) { return }
        if ($clock.Elapsed.TotalSeconds -ge 0.6) {
            throw "set_value could not verify the requested value. Read the current value before retrying; the write may have changed the control."
        }
        Start-Sleep -Milliseconds 50
    }
}

# Toggle, Select, Expand and Collapse return nothing, and a control can ignore them (the app vetoes the change, or
# holds the state in a binding it does not let go of). As with set_value, the state is read back for up to 0.6 s
# and never sent twice; an unverified action may still apply, so the caller is told to observe before retrying.
function Wait-PatternState([scriptblock]$reached) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ($true) {
        $held = $false
        try { $held = [bool](& $reached) } catch { }
        if ($held) { return $true }
        if ($clock.Elapsed.TotalSeconds -ge 0.6) { return $false }
        Start-Sleep -Milliseconds 50
    }
}

function Invoke-VerifiedToggle($pattern) {
    $before = [string]$pattern.Current.ToggleState
    $pattern.Toggle()
    if (-not (Wait-PatternState { [string]$pattern.Current.ToggleState -ne $before })) {
        throw "Toggle could not be verified: the control still reads $before. Read its state before retrying; the toggle may still apply."
    }
}

function Invoke-VerifiedSelect($pattern) {
    $pattern.Select()
    if (-not (Wait-PatternState { $pattern.Current.IsSelected })) {
        throw "Select could not be verified: the item is still not selected. Read its state before retrying; the selection may still apply."
    }
}

function Invoke-VerifiedDisclosure($pattern, [bool]$expand) {
    if ($expand) { $pattern.Expand() } else { $pattern.Collapse() }
    if (-not (Wait-PatternState {
        $state = [string]$pattern.Current.ExpandCollapseState
        if ($expand) { $state -eq "Expanded" -or $state -eq "PartiallyExpanded" } else { $state -eq "Collapsed" }
    })) {
        $action = if ($expand) { "Expand" } else { "Collapse" }
        throw "$action could not be verified: the item still reads $($pattern.Current.ExpandCollapseState). Read its state before retrying; the change may still apply."
    }
}

function Get-CurrentPatternOrNull($element, $pattern) {
    try {
        return $element.GetCurrentPattern($pattern)
    } catch {
        return $null
    }
}

function Invoke-PreferredClick($element) {
    $invoke = Get-CurrentPatternOrNull $element ([Windows.Automation.InvokePattern]::Pattern)
    if ($null -ne $invoke) {
        $invoke.Invoke()
        return $true
    }
    $selection = Get-CurrentPatternOrNull $element ([Windows.Automation.SelectionItemPattern]::Pattern)
    if ($null -ne $selection) {
        Invoke-VerifiedSelect $selection
        return $true
    }
    $toggle = Get-CurrentPatternOrNull $element ([Windows.Automation.TogglePattern]::Pattern)
    if ($null -ne $toggle) {
        Invoke-VerifiedToggle $toggle
        return $true
    }
    # A Win32 button that UI Automation shows without a pattern, such as the split Open button of a file dialog.
    $handle = Get-NativeWindowHandle $element
    if ($handle -ne [IntPtr]::Zero) {
        $className = [OCUWin32]::ClassName($handle)
        if ($className -match '(^|\.)BUTTON(\.|$)' -and [OCUWin32]::IsWindowEnabled($handle)) {
            if (-not [OCUWin32]::PostMessage($handle, $BM_CLICK, [IntPtr]::Zero, [IntPtr]::Zero)) { throw "PostMessage BM_CLICK delivery failed." }
            Add-ActionNote "click: sent BM_CLICK to the $className window, which has no UI Automation pattern."
            return $true
        }
    }
    return $false
}

function Invoke-SecondaryAction($element, [string]$action) {
    switch ($action.ToLowerInvariant()) {
        "invoke" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.InvokePattern]::Pattern)
            if ($null -ne $pattern) { $pattern.Invoke(); return }
        }
        "toggle" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.TogglePattern]::Pattern)
            if ($null -ne $pattern) { Invoke-VerifiedToggle $pattern; return }
        }
        "select" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.SelectionItemPattern]::Pattern)
            if ($null -ne $pattern) { Invoke-VerifiedSelect $pattern; return }
        }
        "expand" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ExpandCollapsePattern]::Pattern)
            if ($null -ne $pattern) { Invoke-VerifiedDisclosure $pattern $true; return }
        }
        "collapse" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ExpandCollapsePattern]::Pattern)
            if ($null -ne $pattern) { Invoke-VerifiedDisclosure $pattern $false; return }
        }
        "scrollintoview" {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ScrollItemPattern]::Pattern)
            if ($null -ne $pattern) { $pattern.ScrollIntoView(); return }
        }
        "setfocus" {
            if (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_STRICT_BACKGROUND") { throw "SetFocus is refused: OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 rules out focus changes; nothing was sent." }
            if (-not (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_WINDOWS_ALLOW_FOCUS_ACTIONS")) {
                throw "SetFocus is disabled by default to avoid stealing user focus; set OPEN_COMPUTER_USE_WINDOWS_ALLOW_FOCUS_ACTIONS=1 to enable it."
            }
            $element.SetFocus()
            return
        }
    }
    throw "$action is not a valid secondary action for $($operation.element.index)"
}

function Invoke-Scroll($element, [string]$direction, [double]$pages) {
    $scroll = Get-CurrentPatternOrNull $element ([Windows.Automation.ScrollPattern]::Pattern)
    if ($null -eq $scroll) {
        return $false
    }
    $horizontal = [Windows.Automation.ScrollAmount]::NoAmount
    $vertical = [Windows.Automation.ScrollAmount]::NoAmount
    if ($direction -eq "up") { $vertical = [Windows.Automation.ScrollAmount]::LargeDecrement }
    elseif ($direction -eq "down") { $vertical = [Windows.Automation.ScrollAmount]::LargeIncrement }
    elseif ($direction -eq "left") { $horizontal = [Windows.Automation.ScrollAmount]::LargeDecrement }
    elseif ($direction -eq "right") { $horizontal = [Windows.Automation.ScrollAmount]::LargeIncrement }
    $repeat = [math]::Max(1, [int][math]::Ceiling($pages))
    for ($i = 0; $i -lt $repeat; $i++) {
        try {
            $scroll.Scroll($horizontal, $vertical)
        } catch {
            # A provider may act before throwing, even on the first page. Never
            # replay an attempted pattern action through a second input method.
            throw "ScrollPattern failed after $i completed page calls; scrolling may already have occurred. Run get_app_state before retrying. No wheel fallback was sent."
        }
        Start-Sleep -Milliseconds 40
    }
    return $true
}

function Find-TextEntryElement($process) {
    $focused = $null
    try { $focused = [Windows.Automation.AutomationElement]::FocusedElement } catch { }
    if ($null -ne $focused -and $focused.Current.ProcessId -eq $process.Id) {
        $focusedValue = Get-CurrentPatternOrNull $focused ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -ne $focusedValue) {
            if ($focusedValue.Current.IsReadOnly) { throw "The focused text field is read-only." }
            return $focused
        }
        throw "The focused control is not a writable text field; refusing to choose another field."
    }

    # Count all textual controls, including read-only fields and Document controls
    # without ValuePattern. Filtering by writability first can hide the real target.
    $all = @(Get-AllElements (Get-MainElement $process))
    $textFields = @($all | Where-Object { (Get-ElementControlTypeName $_) -match "Edit|Document" })
    if ($textFields.Count -gt 1) {
        throw "$($process.ProcessName) has $($textFields.Count) text fields and none has keyboard focus, so type_text cannot tell which one to type into. Click the field first, or use set_value."
    }
    if ($textFields.Count -eq 1) {
        $valuePattern = Get-CurrentPatternOrNull $textFields[0] ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -eq $valuePattern -or $valuePattern.Current.IsReadOnly) {
            throw "The only text field is read-only or has no writable ValuePattern."
        }
        return $textFields[0]
    }
    return $null
}

function Get-NativeWindowHandle($element) {
    $handle = Get-ElementInt64 $element "NativeWindowHandle"
    if ($handle -le 0) {
        return [IntPtr]::Zero
    }
    return [IntPtr]$handle
}

function Test-TextWindowHandleCandidate($process, $element) {
    if ($null -eq $element) {
        return $false
    }
    $handle = Get-NativeWindowHandle $element
    if ($handle -eq [IntPtr]::Zero -or $handle -eq [IntPtr]$process.MainWindowHandle) {
        return $false
    }
    $controlType = Get-ElementControlTypeName $element
    $className = Get-ElementString $element "ClassName"
    return (
        $controlType -like "*Edit*" -or
        $controlType -like "*Document*" -or
        $className -like "*Edit*" -or
        $className -like "*Rich*" -or
        $className -like "*Text*"
    )
}

function Find-TextEntryWindowHandle($process, $preferredElement) {
    # Do not replace a selected UIA target with some other child HWND.
    if (Test-TextWindowHandleCandidate $process $preferredElement) {
        return Get-NativeWindowHandle $preferredElement
    }
    return [IntPtr]::Zero
}

function Invoke-TypeText($process, [string]$text) {
    # The edit control with keyboard focus is the one typing would reach. UI Automation's focused element only
    # names it while the app is in the foreground; the window's own thread can name it otherwise.
    $hwnd = [IntPtr]$process.MainWindowHandle
    $focus = $hwnd
    if (-not $process.Hosted) { $focus = Get-PostedKeyTarget $hwnd }
    if ($focus -ne $hwnd -and (Test-EditWindowClass ([OCUWin32]::ClassName($focus)))) {
        if (([OCUWin32]::GetWindowLong($focus, $GWL_STYLE) -band $ES_READONLY) -ne 0) {
            throw "The focused text field is read-only."
        }
        return (Send-TextToEditHandle $focus $text $null)
    }
    if ($focus -ne $hwnd) {
        throw "The focused control is not a supported text field; refusing to choose another field."
    }
    $element = Find-TextEntryElement $process
    $targetHwnd = Find-TextEntryWindowHandle $process $element
    if ($targetHwnd -ne [IntPtr]::Zero -and (Send-TextToEditHandle $targetHwnd $text $element)) {
        return $true
    }

    if ($null -ne $element) {
        $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -ne $valuePattern -and -not $valuePattern.Current.IsReadOnly) {
            if (-not (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK")) {
                throw "UIA ValuePattern text fallback is disabled by default because it may bring the target app to the foreground; set OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK=1 to enable it."
            }
            $current = ""
            try { $current = [string]$valuePattern.Current.Value } catch {}
            $valuePattern.SetValue($current + $text)
            return $true
        }
    }
    return $false
}

if ($Serve) {
    # Run the same dispatch block as a one-shot call, found in this script's own syntax tree, in script scope.
    # The bridge sends one operation per process, so each call starts with fresh UI Automation state.
    $selfTokens = $null; $selfErrors = $null
    $selfAst = [System.Management.Automation.Language.Parser]::ParseFile($PSCommandPath, [ref]$selfTokens, [ref]$selfErrors)
    $dispatchAst = @($selfAst.EndBlock.Statements | Where-Object {
        $_ -is [System.Management.Automation.Language.TryStatementAst] -and $_.Body.Extent.Text -match '\$operation\.tool'
    })
    if ($dispatchAst.Count -ne 1) { throw "Serve mode could not find the operation dispatch block" }
    $dispatchBlock = [scriptblock]::Create($dispatchAst[0].Extent.Text)
    $responsePrefix = [string][char]0x1E + "OCU "
    $stdin = New-Object System.IO.StreamReader ([Console]::OpenStandardInput()), (New-Object System.Text.UTF8Encoding $false)
    $stdout = [Console]::Out
    $stdout.WriteLine($responsePrefix + '{"ok":true,"ready":true}')
    $stdout.Flush()
    # A name of its own: tests load the definitions that come before the one-shot operation line below.
    while ($null -ne ($requestLine = $stdin.ReadLine())) {
        if ([string]::IsNullOrWhiteSpace($requestLine)) { continue }
        $response = $null
        try {
            $operation = $requestLine | ConvertFrom-Json
            # Discard stray pipeline output so only the response line reaches the bridge.
            . $dispatchBlock | Out-Null
        } catch {
            $response = [pscustomobject]@{ ok = $false; error = $_.Exception.Message }
        }
        if ($null -eq $response) { $response = [pscustomobject]@{ ok = $false; error = "The operation produced no response" } }
        $stdout.WriteLine($responsePrefix + ($response | ConvertTo-Json -Depth 50 -Compress))
        $stdout.Flush()
        break
    }
    exit 0
}

# Read the operation file as UTF-8 explicitly. Windows PowerShell 5.1's
# Get-Content defaults to the system ANSI code page (e.g. GBK on Chinese
# systems) for files without a BOM, which corrupts non-ASCII input such as
# Chinese text passed to set_value/type_text.
$operationJson = [System.IO.File]::ReadAllText($OperationPath, [System.Text.Encoding]::UTF8)
$operation = $operationJson | ConvertFrom-Json

try {
    if ($operation.tool -eq "list_apps") {
        $response = [pscustomobject]@{ ok = $true; text = (List-Apps) }
    } elseif ($operation.tool -eq "list_windows") {
        $response = [pscustomobject]@{ ok = $true; text = (List-Windows ([string]$operation.app)) }
    } elseif ($operation.tool -eq "screenshot") {
        $response = Invoke-ScreenCapture $operation
    } elseif ($operation.tool -eq "zoom") {
        $response = Invoke-ScreenZoom $operation
    } elseif ($operation.tool -eq "get_app_state") {
        $observation = Resolve-ObservationOptions $operation
        $response = [pscustomobject]@{ ok = $true; snapshot = (Build-Snapshot $operation.app (Resolve-TextLimit $operation.text_limit) ([int]$operation.max_tree_nodes) ([int]$operation.max_tree_depth) $observation.include_ax $observation.include_screenshot ([long]$operation.window_id)) }
    } else {
        $foregroundBefore = Get-ForegroundHandle
        # Act on the window the caller observed (window_id), not whichever window of the app is now on top.
        $process = if ([long]$operation.window_id -gt 0) { Resolve-WindowById $operation.app ([long]$operation.window_id) } else { Resolve-App $operation.app }
        Assert-AppNotRefused $process
        $hwnd = [IntPtr]$process.MainWindowHandle
        if (($operation.expected_pid -gt 0 -and $process.Id -ne $operation.expected_pid) -or
            ($operation.windowHandle -gt 0 -and [long]$hwnd -ne $operation.windowHandle)) {
            throw "Target process/window changed; run get_app_state before acting."
        }
        if ($process.Enabled -eq $false) { throw "Target window is disabled and no active modal window was found; observe the app again before input." }
        if ($null -ne $process.ModalOwner) { Assert-InputAllowed $process.ModalOwner }
        Assert-InputAllowed $process
        # Before anything is sent: input posted to a hung window waits in its queue and lands whenever it recovers.
        Assert-WindowResponds $hwnd $process.ProcessName
        if ($process.Hosted) { Assert-WindowResponds ([IntPtr]$process.ContentWindowHandle) $process.ProcessName }
        $windowBounds = $operation.windowBounds
        $element = Find-Element $process $operation.element
        if ($null -ne $element -and $null -ne $operation.element.windowHandle -and [long]$operation.element.windowHandle -gt 0 -and [long]$operation.element.windowHandle -ne [long]$hwnd) {
            # A popup element: its frame is relative to the observed window. Re-express it relative to the popup
            # and deliver any posted fallback to the popup's HWND.
            $popupHwnd = [IntPtr][long]$operation.element.windowHandle
            $popupBounds = Get-VisiblePopupFrame $popupHwnd
            if ($null -eq $popupBounds) { throw "The popup window holding element $($operation.element.index) is no longer visible. Run get_app_state again; nothing was sent." }
            Assert-WindowResponds $popupHwnd $process.ProcessName
            if ($null -ne $operation.element.frame -and $null -ne $windowBounds) {
                $operation.element.frame = New-Frame ($operation.element.frame.x + $windowBounds.x - $popupBounds.x) ($operation.element.frame.y + $windowBounds.y - $popupBounds.y) $operation.element.frame.width $operation.element.frame.height
            }
            $windowBounds = $popupBounds
            $hwnd = $popupHwnd
            $script:PopupTargetHwnd = $popupHwnd
        }

        switch ($operation.tool) {
            "click" {
                $ownedDialog = $null -ne $process.ModalOwner -and
                    $process.WindowClass -eq "#32770" -and $hwnd -eq [IntPtr]$process.MainWindowHandle
                $clickMethod = [string]$operation.click_method
                if ([string]::IsNullOrWhiteSpace($clickMethod)) { $clickMethod = "auto" }

                if ($clickMethod -eq "accessibility") {
                    if ($null -eq $element) { throw "click_method 'accessibility' requires element_index" }
                    if ($operation.mouse_button -eq "right" -or $operation.mouse_button -eq "middle") {
                        throw "click_method 'accessibility' does not support mouse_button '$($operation.mouse_button)'"
                    }
                    if (-not (Invoke-PreferredClick $element)) {
                        throw "click_method 'accessibility' could not click the requested element"
                    }
                } elseif ($clickMethod -eq "app_post") {
                    if ($process.Hosted) { throw "Posted input to a hosted app frame is unsupported; use accessibility or explicitly enabled global input." }
                    Assert-UsableWindowBounds $windowBounds
                    if ($null -ne $operation.element -and $null -ne $operation.element.frame) {
                        $point = Get-ScreenPoint $operation.element.frame $windowBounds
                    } else {
                        $point = [pscustomobject]@{
                            x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                            y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                        }
                    }
                    if ($null -ne $operation.element) { $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds }
                    $postedNote = Get-PostedMouseNote $hwnd $point.x $point.y "click"
                    Send-MouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds -OwnedDialog:$ownedDialog
                    Add-ActionNote $postedNote
                } elseif ($clickMethod -eq "global") {
                    if (-not (Test-GlobalPointerFallbackEnabled)) {
                        throw "click_method 'global' requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 because it may move the system pointer and change foreground focus"
                    }
                    Assert-UsableWindowBounds $windowBounds
                    if ($null -ne $operation.element -and $null -ne $operation.element.frame) {
                        $point = Get-ScreenPoint $operation.element.frame $windowBounds
                    } else {
                        $point = [pscustomobject]@{
                            x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                            y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                        }
                    }
                    if ($null -ne $operation.element) { $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds }
                    Send-GlobalMouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds
                } elseif ($clickMethod -eq "sky_click") {
                    throw "click_method 'sky_click' is not supported on Windows"
                } elseif ($clickMethod -eq "auto") {
                    $handled = $false
                    if ($null -ne $element -and $operation.mouse_button -ne "right" -and $operation.mouse_button -ne "middle") {
                        $handled = Invoke-PreferredClick $element
                    }
                    if (-not $handled) {
                        Assert-UsableWindowBounds $windowBounds
                        if ($null -ne $operation.element -and $null -ne $operation.element.frame) {
                            $point = Get-ScreenPoint $operation.element.frame $windowBounds
                        } else {
                            $point = [pscustomobject]@{
                                x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                                y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                            }
                        }
                        if (Test-GlobalPointerFallbackEnabled) {
                            if ($null -ne $operation.element) { $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds }
                            Send-GlobalMouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds
                        } else {
                            if ($null -ne $operation.element) { $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds }
                            if ($process.Hosted) { throw "Posted input to a hosted app frame is unsupported; use accessibility or explicitly enabled global input." }
                            Assert-PostedClickReceived $hwnd $point.x $point.y
                            $postedNote = Get-PostedMouseNote $hwnd $point.x $point.y "click"
                            Send-MouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds -OwnedDialog:$ownedDialog
                            Add-ActionNote $postedNote
                        }
                    }
                } else {
                    throw "Invalid click_method '$clickMethod'"
                }
            }
            "perform_secondary_action" {
                if ($null -eq $element) { throw "unknown element_index '$($operation.element.index)'" }
                Invoke-SecondaryAction $element $operation.action
            }
            "scroll" {
                $handled = $false
                if ($null -ne $element) {
                    $handled = Invoke-Scroll $element $operation.direction ([double]$operation.pages)
                }
                if (-not $handled) {
                    Assert-UsableWindowBounds $windowBounds
                    $point = Get-ScreenPoint $operation.element.frame $windowBounds
                    if (Test-GlobalPointerFallbackEnabled) { $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds }
                    if ($process.Hosted -and -not (Test-GlobalPointerFallbackEnabled)) { throw "Posted scroll to a hosted app frame is unsupported; use a ScrollPattern element or explicitly enabled global input." }
                    $postedNote = Get-PostedMouseNote $hwnd $point.x $point.y "scroll"
                    Send-Scroll $hwnd $point.x $point.y $operation.direction ([double]$operation.pages) $windowBounds
                    if (-not (Test-GlobalPointerFallbackEnabled)) { Add-ActionNote $postedNote }
                }
            }
            "drag" {
                Assert-UsableWindowBounds $windowBounds
                $fromX = [int][math]::Round($windowBounds.x + [double]$operation.from_x); $fromY = [int][math]::Round($windowBounds.y + [double]$operation.from_y)
                $postedNote = Get-PostedMouseNote $hwnd $fromX $fromY "drag"
                Send-Drag $hwnd $fromX $fromY ([int][math]::Round($windowBounds.x + [double]$operation.to_x)) ([int][math]::Round($windowBounds.y + [double]$operation.to_y)) $windowBounds
                if (-not (Test-GlobalPointerFallbackEnabled)) { Add-ActionNote $postedNote }
            }
            "hover" {
                Assert-UsableWindowBounds $windowBounds
                if ($null -ne $operation.element) {
                    if ($null -eq $element) { throw "unknown element_index '$($operation.element.index)'" }
                    $point = Resolve-GlobalElementPoint $element $operation.element $windowBounds
                } else {
                    $point = [pscustomobject]@{
                        x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                        y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                    }
                }
                if (Test-GlobalPointerFallbackEnabled) {
                    Send-GlobalMouseMove $hwnd $point.x $point.y $windowBounds
                    Start-Sleep -Milliseconds 500
                    Add-ActionNote "hover: moved the real pointer to screen ($($point.x), $($point.y))."
                } else {
                    if ($process.Hosted) { throw "Posted input to a hosted app frame is unsupported; use explicitly enabled global input." }
                    $postedNote = Get-PostedMouseNote $hwnd $point.x $point.y "hover"
                    Send-MouseHover $hwnd $point.x $point.y $windowBounds
                    Add-ActionNote $postedNote
                }
            }
            "type_text" {
                if (-not (Invoke-TypeText $process $operation.text)) {
                    if ($process.Hosted) { throw "Posted text to a hosted app frame is unsupported; use set_value on a supported text field." }
                    Send-Text (Get-PostedKeyTarget $hwnd) $operation.text
                }
            }
            "press_key" {
                if ($process.Hosted -and $operation.key_method -ne "global") { throw "Posted keys to a hosted app frame are unsupported; use key_method=global with global input explicitly enabled." }
                $key = [string]$operation.key
                if ($operation.key_method -ne "global" -and $key.Length -gt 1 -and $key.Contains("+")) {
                    Add-ActionNote (Invoke-BackgroundChord $process $hwnd $key)
                } else {
                    Send-Key $hwnd $key $operation.key_method
                }
            }
            "select_text" {
                if ($null -eq $element) { throw "unknown element_index '$($operation.element.index)'" }
                Add-ActionNote (Invoke-SelectText $element ([string]$operation.text))
            }
            "set_value" {
                if ($null -eq $element) { throw "unknown element_index '$($operation.element.index)'" }
                $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
                if ($null -eq $valuePattern) {
                    throw "Cannot set a value for an element that is not settable"
                }
                Invoke-VerifiedSetValue $valuePattern ([string]$operation.value)
            }
            default {
                throw "unsupportedTool(`"$($operation.tool)`")"
            }
        }

        Start-Sleep -Milliseconds 120
        # The action has been delivered. Failing to read the window afterwards (the click closed it) does not
        # undo it, and reporting the action as failed invites a retry that acts twice.
        if ($operation.skip_observation -eq $true) {
            # A step inside perform_actions: only the last step observes the window.
            $response = [pscustomobject]@{ ok = $true }
        } else {
            try {
                $response = [pscustomobject]@{ ok = $true; snapshot = (Build-Snapshot $operation.app -WindowId ([long]$operation.window_id) -FallBackToApp) }
            } catch {
                $response = [pscustomobject]@{ ok = $true; observationError = $_.Exception.Message }
            }
        }
        $foregroundNote = Get-ForegroundTakenNote $foregroundBefore $process
        if ($foregroundNote) { Add-ActionNote $foregroundNote }
        if ($script:ActionNotes.Count -gt 0) { $response | Add-Member -NotePropertyName notice -NotePropertyValue ($script:ActionNotes -join "`n") }
    }
} catch {
    $message = $_.Exception.Message
    if (-not [string]::IsNullOrWhiteSpace($_.ScriptStackTrace)) {
        $message = "$message at $($_.ScriptStackTrace)"
    }
    $response = [pscustomobject]@{ ok = $false; error = $message }
}

$response | ConvertTo-Json -Depth 50 -Compress
