param(
    [string]$OperationPath,
    [switch]$DefinitionsOnly
)

$ErrorActionPreference = "Stop"
$MinimumScreenshotDimension = 24
$MinimumScreenshotArea = 20000
$HangProbeTimeoutMs = 1000
$DefaultTextLimit = 500
$AccessibilityTreeMaxNodeCount = 1200
$AccessibilityTreeMaxDepth = 64

# Set output encoding to UTF-8 to properly handle non-ASCII characters
$OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -AssemblyName System.Drawing

Add-Type -ReferencedAssemblies UIAutomationClient -TypeDefinition @"
using System;
using System.Collections.Generic;
using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows.Automation;

public static class OCUWin32 {
    [DllImport("dwmapi.dll")]
    public static extern int DwmGetWindowAttribute(IntPtr hWnd, int attribute, out int value, int valueSize);

    public class TopWindow {
        public IntPtr Handle, Owner, ContentHandle;
        public uint ProcessId, HostProcessId;
        public bool Enabled, Hosted;
        public string Title, ClassName;
        public uint Style, ExStyle;
    }

    [DllImport("user32.dll")]
    private static extern IntPtr GetWindow(IntPtr hwnd, uint command);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr FindWindowEx(IntPtr parent, IntPtr after, string className, string title);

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
            if (ClassNameOf(hwnd) == "ApplicationFrameWindow") {
                IntPtr core = FindWindowEx(hwnd, IntPtr.Zero, "Windows.UI.Core.CoreWindow", null);
                uint corePid;
                if (core != IntPtr.Zero && GetWindowThreadProcessId(core, out corePid) != 0 && corePid != 0) {
                    window.Hosted = corePid != window.ProcessId;
                    window.ContentHandle = core;
                    window.ProcessId = corePid;
                }
            }
            window.ClassName = ClassNameOf(hwnd);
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

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")]
    public static extern int GetWindowLong(IntPtr hwnd, int index);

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

    [StructLayout(LayoutKind.Sequential)]
    private struct LASTINPUTINFO { public uint size, tick; }
    [DllImport("user32.dll")]
    private static extern bool GetLastInputInfo(ref LASTINPUTINFO info);
    public static long InputAge() {
        LASTINPUTINFO info = new LASTINPUTINFO { size = 8 };
        if (!GetLastInputInfo(ref info)) return -1;
        uint age = unchecked((uint)Environment.TickCount - info.tick);
        return age > int.MaxValue ? -1 : (long)age;
    }

    // UIA's default-provider stack walk cannot inspect PowerShell dynamic frames.
    // Keep a managed frame present, including on ARM64 tail-call paths.
    [MethodImpl(MethodImplOptions.NoInlining)]
    public static void InitializeUIAutomation() {
        try { ClientSettings.RegisterClientSideProviders(new ClientSideProviderDescription[0]); }
        finally { GC.KeepAlive(typeof(OCUWin32)); }
    }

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

    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool PrintWindow(IntPtr hwnd, IntPtr hdc, uint flags);

    [DllImport("user32.dll")]
    public static extern bool IsIconic(IntPtr hwnd);

    [DllImport("user32.dll")]
    public static extern bool ScreenToClient(IntPtr hWnd, ref POINT point);

    [DllImport("user32.dll")]
    public static extern bool GetClientRect(IntPtr hwnd, out RECT rect);

    [DllImport("user32.dll")]
    public static extern IntPtr ChildWindowFromPointEx(IntPtr hwnd, POINT point, uint flags);

    [DllImport("user32.dll")]
    public static extern bool IsWindowEnabled(IntPtr hwnd);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool SetProcessDpiAwarenessContext(IntPtr context);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);

    [DllImport("user32.dll")]
    public static extern IntPtr GetThreadDpiAwarenessContext();

    [DllImport("user32.dll")]
    public static extern int GetAwarenessFromDpiAwarenessContext(IntPtr context);

    // Hit-test within the requested window even when another application covers it.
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
            // Keep disabled children in the hit-test so clicks are refused rather than sent to a parent.
            IntPtr child = ChildWindowFromPointEx(current, point, 1);
            if (child == IntPtr.Zero || child == current) return current;
            current = child;
        }
        throw new InvalidOperationException("Click target hierarchy is too deep.");
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern bool PostMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr SendMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr SendMessage(IntPtr hWnd, UInt32 msg, IntPtr wParam, string lParam);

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

    [DllImport("user32.dll")]
    public static extern bool IsChild(IntPtr parent, IntPtr child);

    public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern bool EnumWindows(EnumWindowsProc callback, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint processId);

    [DllImport("user32.dll")]
    public static extern bool IsWindow(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern bool IsWindowVisible(IntPtr hWnd);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern int GetClassName(IntPtr hWnd, StringBuilder name, int count);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern int GetWindowText(IntPtr hWnd, StringBuilder text, int count);

    // Process.MainWindowHandle reports one window per process and flips between the windows of a
    // shared host (ApplicationFrameHost owns every UWP frame). Enumerate the real top-level windows.
    public static long[] TopLevelWindows(uint processId) {
        var found = new List<long>();
        EnumWindows(delegate(IntPtr hWnd, IntPtr lParam) {
            uint owner;
            GetWindowThreadProcessId(hWnd, out owner);
            if (owner == processId && IsWindowVisible(hWnd)) { found.Add(hWnd.ToInt64()); }
            return true;
        }, IntPtr.Zero);
        return found.ToArray();
    }

    public static long[] AllTopLevelWindows() {
        var found = new List<long>();
        EnumWindows(delegate(IntPtr hWnd, IntPtr lParam) {
            if (IsWindowVisible(hWnd)) { found.Add(hWnd.ToInt64()); }
            return true;
        }, IntPtr.Zero);
        return found.ToArray();
    }

    public static string ClassNameOf(IntPtr hWnd) {
        var name = new StringBuilder(256);
        return GetClassName(hWnd, name, name.Capacity) > 0 ? name.ToString() : "";
    }

    public static string WindowTextOf(IntPtr hWnd) {
        var text = new StringBuilder(1024);
        return GetWindowText(hWnd, text, text.Capacity) > 0 ? text.ToString() : "";
    }

    public static uint OwnerProcessOf(IntPtr hWnd) {
        uint processId;
        GetWindowThreadProcessId(hWnd, out processId);
        return processId;
    }

    public static bool IsAlive(IntPtr hWnd) { return hWnd != IntPtr.Zero && IsWindow(hWnd); }

    [DllImport("user32.dll")]
    public static extern IntPtr GetForegroundWindow();

    [DllImport("user32.dll")]
    public static extern IntPtr GetAncestor(IntPtr hWnd, uint flags);

    [DllImport("user32.dll")]
    public static extern bool EnumChildWindows(IntPtr parent, EnumWindowsProc callback, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern int GetSystemMetrics(int index);

    // The frame window of a hosted app (UWP ApplicationFrameWindow, Chromium widget) never sees keyboard
    // or mouse messages; the hosted input window does.
    public static IntPtr FindChildByClass(IntPtr parent, string[] classes) {
        IntPtr found = IntPtr.Zero;
        EnumChildWindows(parent, delegate(IntPtr hWnd, IntPtr lParam) {
            string name = ClassNameOf(hWnd);
            for (int i = 0; i < classes.Length; i++) {
                if (name == classes[i]) { found = hWnd; return false; }
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }

    [StructLayout(LayoutKind.Explicit, Size = 40)]
    public struct KeyInput {
        [FieldOffset(0)] public uint type;
        [FieldOffset(8)] public ushort virtualKey;
        [FieldOffset(10)] public ushort scanCode;
        [FieldOffset(12)] public uint flags;
        [FieldOffset(16)] public uint time;
        [FieldOffset(24)] public IntPtr extraInfo;
    }

    [StructLayout(LayoutKind.Explicit, Size = 40)]
    public struct PointerInput {
        [FieldOffset(0)] public uint type;
        [FieldOffset(8)] public int dx;
        [FieldOffset(12)] public int dy;
        [FieldOffset(16)] public uint mouseData;
        [FieldOffset(20)] public uint flags;
        [FieldOffset(24)] public uint time;
        [FieldOffset(32)] public IntPtr extraInfo;
    }

    [DllImport("user32.dll", SetLastError = true)]
    public static extern uint SendInput(uint count, KeyInput[] inputs, int size);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern uint SendInput(uint count, PointerInput[] inputs, int size);

    const uint KEY_UP = 0x0002;
    const uint MOUSE_MOVE = 0x0001;
    const uint MOUSE_LEFT_DOWN = 0x0002;
    const uint MOUSE_LEFT_UP = 0x0004;
    const uint MOUSE_RIGHT_DOWN = 0x0008;
    const uint MOUSE_RIGHT_UP = 0x0010;
    const uint MOUSE_MIDDLE_DOWN = 0x0020;
    const uint MOUSE_MIDDLE_UP = 0x0040;
    const uint MOUSE_ABSOLUTE = 0x8000;
    const uint MOUSE_VIRTUALDESK = 0x4000;

    // Real keyboard input: the only way to deliver modifier and navigation keys to hosted apps.
    public static bool SendKeyChord(ushort virtualKey, bool shift, bool control, bool alt) {
        var inputs = new List<KeyInput>();
        if (control) { inputs.Add(KeyEvent(0x11, false)); }
        if (shift) { inputs.Add(KeyEvent(0x10, false)); }
        if (alt) { inputs.Add(KeyEvent(0x12, false)); }
        inputs.Add(KeyEvent(virtualKey, false));
        inputs.Add(KeyEvent(virtualKey, true));
        if (alt) { inputs.Add(KeyEvent(0x12, true)); }
        if (shift) { inputs.Add(KeyEvent(0x10, true)); }
        if (control) { inputs.Add(KeyEvent(0x11, true)); }
        return SendInput((uint)inputs.Count, inputs.ToArray(), 40) == (uint)inputs.Count;
    }

    static KeyInput KeyEvent(ushort virtualKey, bool up) {
        var input = new KeyInput();
        input.type = 1;
        input.virtualKey = virtualKey;
        if (up) { input.flags = KEY_UP; }
        return input;
    }

    public static bool SendPointerClick(int screenX, int screenY, string button, int count) {
        int left = GetSystemMetrics(76), top = GetSystemMetrics(77);
        int width = GetSystemMetrics(78), height = GetSystemMetrics(79);
        if (width < 2 || height < 2) { return false; }
        if (screenX < left || screenY < top || (long)screenX >= (long)left + width || (long)screenY >= (long)top + height) { return false; }
        var move = new PointerInput();
        move.type = 0;
        move.dx = (int)Math.Round(((double)screenX - left) * 65535.0 / (width - 1));
        move.dy = (int)Math.Round(((double)screenY - top) * 65535.0 / (height - 1));
        move.flags = MOUSE_MOVE | MOUSE_ABSOLUTE | MOUSE_VIRTUALDESK;
        uint downFlag = MOUSE_LEFT_DOWN, upFlag = MOUSE_LEFT_UP;
        if (button == "right") { downFlag = MOUSE_RIGHT_DOWN; upFlag = MOUSE_RIGHT_UP; }
        else if (button == "middle") { downFlag = MOUSE_MIDDLE_DOWN; upFlag = MOUSE_MIDDLE_UP; }
        var events = new List<PointerInput>();
        events.Add(move);
        int repeat = Math.Max(1, count);
        for (int i = 0; i < repeat; i++) {
            var down = new PointerInput(); down.type = 0; down.flags = downFlag; events.Add(down);
            var up = new PointerInput(); up.type = 0; up.flags = upFlag; events.Add(up);
        }
        return SendInput((uint)events.Count, events.ToArray(), 40) == (uint)events.Count;
    }
}
"@

function Initialize-PhysicalCoordinates {
    # UIA and screenshots use physical pixels. A host-selected process context may
    # be immutable, so verify the thread override before reading window geometry.
    $context = [IntPtr](-4)
    try { [void][OCUWin32]::SetProcessDpiAwarenessContext($context) } catch { }
    $previous = [OCUWin32]::SetThreadDpiAwarenessContext($context)
    if ($previous -eq [IntPtr]::Zero -or
        [OCUWin32]::GetAwarenessFromDpiAwarenessContext([OCUWin32]::GetThreadDpiAwarenessContext()) -ne 2) {
        throw 'Cannot establish per-monitor physical coordinates for the Windows bridge.'
    }
}

Initialize-PhysicalCoordinates
[OCUWin32]::InitializeUIAutomation()

$WM_SETTEXT = 0x000C
$WM_MOUSEMOVE = 0x0200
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
    if ($null -eq $localFrame -or $null -eq $windowBounds) {
        return $null
    }
    [pscustomobject]@{
        x = [int][math]::Round($windowBounds.x + $localFrame.x + ($localFrame.width / 2))
        y = [int][math]::Round($windowBounds.y + $localFrame.y + ($localFrame.height / 2))
    }
}

function Assert-OperationActive {
    if ($null -ne $script:OperationCancelled -and (& $script:OperationCancelled)) {
        $script:sdkCode = 'CANCELLED'
        throw 'Action cancelled during execution'
    }
}

# ApplicationFrameHost hosts the frame window of every UWP app and Chromium-based apps host their
# content in a render widget child. Messages posted to the frame window are discarded, so messages
# have to be posted to the window that actually owns the keyboard/mouse input queue.
function Get-InputWindowHandle([IntPtr]$hwnd) {
    if ($hwnd -eq [IntPtr]::Zero) {
        return $hwnd
    }
    $class = [OCUWin32]::ClassNameOf($hwnd)
    if ($class -eq 'ApplicationFrameWindow') {
        $child = [OCUWin32]::FindChildByClass($hwnd, @('Windows.UI.Core.CoreWindow', 'ApplicationFrameInputSinkWindow'))
        if ($child -ne [IntPtr]::Zero) {
            return $child
        }
    } elseif ($class -like 'Chrome_WidgetWin*') {
        $child = [OCUWin32]::FindChildByClass($hwnd, @('Chrome_RenderWidgetHostHWND'))
        if ($child -ne [IntPtr]::Zero) {
            return $child
        }
    }
    return $hwnd
}

function Test-WindowForeground([IntPtr]$hwnd) {
    $foreground = [OCUWin32]::GetForegroundWindow()
    if ($foreground -eq [IntPtr]::Zero -or $hwnd -eq [IntPtr]::Zero) {
        return $false
    }
    if ($foreground -eq $hwnd) {
        return $true
    }
    return ([OCUWin32]::GetAncestor($foreground, 2) -eq [OCUWin32]::GetAncestor($hwnd, 2))
}

# Hosted content (UWP/Chromium) never receives posted mouse messages, and real pointer input needs the
# target to own the pointer. Hit-test through UI Automation and use the element's own pattern instead: that is
# what the click means semantically, and it works in the background.
# The smallest element of the target's own tree that contains the point. Unlike
# AutomationElement.FromPoint this ignores which window is on top, so it also works for covered windows.
function Get-ElementAtScreenPoint([IntPtr]$hwnd, [int]$x, [int]$y) {
    try {
        $root = Get-MainElement $null $hwnd
        $all = $root.FindAll([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.Condition]::TrueCondition)
        $best = $null
        $bestArea = [double]::MaxValue
        $limit = [math]::Min($all.Count, 2000)
        for ($i = 0; $i -lt $limit; $i++) {
            $element = $all.Item($i)
            try {
                $rect = $element.Current.BoundingRectangle
                if ($rect.IsEmpty -or $rect.Width -le 0 -or $rect.Height -le 0) { continue }
                if ($x -lt $rect.X -or $x -gt ($rect.X + $rect.Width) -or $y -lt $rect.Y -or $y -gt ($rect.Y + $rect.Height)) { continue }
                $area = $rect.Width * $rect.Height
                if ($area -lt $bestArea) {
                    $best = $element
                    $bestArea = $area
                }
            } catch {
            }
        }
        return $best
    } catch {
        return $null
    }
}

function Get-ElementParent($element) {
    try {
        return [Windows.Automation.TreeWalker]::ControlViewWalker.GetParent($element)
    } catch {
        return $null
    }
}

function Send-SemanticClick([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [int]$depth = 2) {
    $element = Get-ElementAtScreenPoint $hwnd $screenX $screenY
    if ($null -eq $element) {
        return $false
    }
    $hostPids = @([OCUWin32]::OwnerProcessOf($hwnd), 0)
    $hosted = Get-WindowHostedProcessId $hwnd ([int][OCUWin32]::OwnerProcessOf($hwnd))
    if ($hosted -gt 0) {
        $hostPids += $hosted
    }
    if ([int]$element.Current.ProcessId -notin $hostPids) {
        return $false
    }
    $node = $element
    for ($level = 0; $level -le $depth -and $null -ne $node; $level++) {
        $processId = [int]$node.Current.ProcessId
        if ($processId -notin $hostPids) {
            break
        }
        if (Invoke-PreferredClick $node) {
            return $true
        }
        $node = Get-ElementParent $node
    }
    return $false
}

function Get-ScrollableAncestor($element, [int]$depth = 8) {
    $node = $element
    for ($level = 0; $level -le $depth -and $null -ne $node; $level++) {
        $pattern = Get-CurrentPatternOrNull $node ([Windows.Automation.ScrollPattern]::Pattern)
        if ($null -ne $pattern) {
            return $node
        }
        $node = Get-ElementParent $node
    }
    return $null
}

function Assert-InputWindowBounds([IntPtr]$hwnd, $expected) {
    $current = Get-WindowRectFrame $hwnd
    foreach ($key in @('x', 'y', 'width', 'height')) {
        if ($null -eq $expected -or $null -eq $current -or $current.$key -ne $expected.$key) {
            throw 'Input window geometry changed; observe again.'
        }
    }
}

function Send-MouseClick([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$button, [int]$count, $bounds) {
    Assert-OperationActive
    Assert-InputWindowBounds $hwnd $bounds
    $inputWindow = Get-InputWindowHandle $hwnd
    # Hosted content ignores posted mouse messages: use real pointer input when the target already owns the
    # pointer, otherwise the element action under the point. Classic windows keep posted messages.
    if ($inputWindow -ne $hwnd) {
        if ((Test-WindowForeground $hwnd) -and [OCUWin32]::SendPointerClick($screenX, $screenY, $button, $count)) {
            return
        }
        if ($button -ne 'right' -and $button -ne 'middle' -and (Send-SemanticClick $hwnd $screenX $screenY)) {
            return
        }
        $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
        throw "Coordinate clicks cannot be delivered to this hosted application while it is in the background; click the element instead, or bring the window to the foreground and retry"
    }
    $clickWindow = [OCUWin32]::ClickTarget($hwnd, $screenX, $screenY)
    if ($script:OwnedDialog -eq $hwnd -and $count -eq 1 -and $button -in @("", "left") -and
        $clickWindow -ne $hwnd -and [OCUWin32]::ClassNameOf($clickWindow) -eq "Button") {
        if (-not [OCUWin32]::PostMessage($clickWindow, 0x00F5, [IntPtr]::Zero, [IntPtr]::Zero)) {
            throw "The file dialog button could not be clicked."
        }
        return
    }
    $point = New-Object OCUWin32+POINT
    $point.X = $screenX
    $point.Y = $screenY
    if (-not [OCUWin32]::ScreenToClient($clickWindow, [ref]$point)) { throw 'ScreenToClient failed for click target.' }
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
        Assert-OperationActive
        Assert-InputWindowBounds $hwnd $bounds
        if ([OCUWin32]::ClickTarget($hwnd, $screenX, $screenY) -ne $clickWindow) { throw 'Click target changed; observe again.' }
        $currentPoint = New-Object OCUWin32+POINT
        $currentPoint.X = $screenX; $currentPoint.Y = $screenY
        if (-not [OCUWin32]::ScreenToClient($clickWindow, [ref]$currentPoint) -or
            $currentPoint.X -ne $point.X -or $currentPoint.Y -ne $point.Y) {
            throw 'Click target geometry changed; observe again.'
        }
        if (-not [OCUWin32]::PostMessage($clickWindow, $WM_MOUSEMOVE, [IntPtr]::Zero, $lParam)) { throw 'PostMessage mouse move delivery failed.' }
        try {
            if (-not [OCUWin32]::PostMessage($clickWindow, $down, [IntPtr]$downFlag, $lParam)) { throw 'PostMessage mouse down delivery failed.' }
            Start-Sleep -Milliseconds 35
        } finally {
            if (-not [OCUWin32]::PostMessage($clickWindow, $up, [IntPtr]::Zero, $lParam)) { throw 'PostMessage mouse up delivery failed.' }
        }
        Start-Sleep -Milliseconds 50
    }
}

function Send-Drag([IntPtr]$hwnd, [int]$fromX, [int]$fromY, [int]$toX, [int]$toY) {
    $inputWindow = Get-InputWindowHandle $hwnd
    if ($inputWindow -ne $hwnd) {
        $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
        throw "Dragging cannot be delivered to this hosted application while it is in the background; bring the window to the foreground and retry"
    }
    $dragWindow = [OCUWin32]::ClickTarget($hwnd, $fromX, $fromY)
    if ($dragWindow -eq [IntPtr]::Zero) { throw "Drag start is not inside a usable child window" }
    Assert-WindowResponds $dragWindow 'drag target'
    $start = New-Object OCUWin32+POINT
    $start.X = $fromX
    $start.Y = $fromY
    if (-not [OCUWin32]::ScreenToClient($dragWindow, [ref]$start)) { throw "Drag start changed" }
    $end = New-Object OCUWin32+POINT
    $end.X = $toX
    $end.Y = $toY
    if (-not [OCUWin32]::ScreenToClient($dragWindow, [ref]$end)) { throw "Drag end changed" }

    $steps = 12
    $startParam = ConvertTo-LParam $start.X $start.Y
    Assert-OperationActive
    if (-not [OCUWin32]::PostMessage($dragWindow, $WM_MOUSEMOVE, [IntPtr]::Zero, $startParam)) { throw "Drag start failed" }
    Assert-OperationActive
    $lastParam = $startParam
    if (-not [OCUWin32]::PostMessage($dragWindow, $WM_LBUTTONDOWN, [IntPtr]1, $startParam)) { throw "Drag press failed" }
    try {
        for ($i = 1; $i -le $steps; $i++) {
            Assert-OperationActive
            $x = [int][math]::Round($start.X + (($end.X - $start.X) * $i / $steps))
            $y = [int][math]::Round($start.Y + (($end.Y - $start.Y) * $i / $steps))
            $lastParam = ConvertTo-LParam $x $y
            if (-not [OCUWin32]::PostMessage($dragWindow, $WM_MOUSEMOVE, [IntPtr]1, $lastParam)) { throw "Drag movement failed" }
            Start-Sleep -Milliseconds 20
        }
    } finally {
        if (-not [OCUWin32]::PostMessage($dragWindow, $WM_LBUTTONUP, [IntPtr]::Zero, $lastParam)) { throw "Drag release failed" }
    }
}

function Send-Scroll([IntPtr]$hwnd, [int]$screenX, [int]$screenY, [string]$direction, [double]$pages, $bounds) {
    Assert-OperationActive
    Assert-InputWindowBounds $hwnd $bounds
    # Wheel messages carry screen coordinates, including negative monitor origins.
    $lParam = ConvertTo-LParam $screenX $screenY
    $delta = [int][math]::Round(120 * $pages)
    $message = $WM_MOUSEWHEEL
    if ($direction -eq "down" -or $direction -eq "left") {
        $delta = -1 * $delta
    }
    if ($direction -eq "left" -or $direction -eq "right") {
        $message = $WM_MOUSEHWHEEL
    }
    $wheelWindow = $hwnd
    if (-not [OCUWin32]::PostMessage($wheelWindow, $message, (ConvertTo-WheelWParam $delta), $lParam)) {
        throw 'PostMessage wheel delivery failed.'
    }
}

function Get-PostedKeyTarget([IntPtr]$hwnd) {
    $focus = [OCUWin32]::FocusedWindow($hwnd)
    if ($focus -ne [IntPtr]::Zero -and ($focus -eq $hwnd -or [OCUWin32]::IsChild($hwnd, $focus))) {
        return $focus
    }
    return $hwnd
}

# Edit and RichEdit controls, including WinForms' superclasses (WindowsForms10.EDIT..., WindowsForms10.RichEdit20W...).

function Send-Text([IntPtr]$hwnd, [string]$text) {
    $target = Get-InputWindowHandle $hwnd
    foreach ($char in $text.ToCharArray()) {
        Assert-OperationActive
        if ($char -eq "`r" -or $char -eq "`n") {
            Send-Key $hwnd 'Return'
            continue
        }
        if (-not [OCUWin32]::PostMessage($target, $WM_CHAR, [IntPtr][int][char]$char, [IntPtr]::Zero)) { throw 'PostMessage character delivery failed' }
        Start-Sleep -Milliseconds 8
    }
}

function Send-TextToEditHandle([IntPtr]$hwnd, [string]$text, $element) {
    if ($hwnd -eq [IntPtr]::Zero) {
        return $false
    }

    try {
        [void][OCUWin32]::SendMessage($hwnd, $EM_SETSEL, [IntPtr](-1), [IntPtr](-1))
        [void][OCUWin32]::SendMessage($hwnd, $EM_REPLACESEL, [IntPtr]1, $text)
        return $true
    } catch {
    }

    try {
        $current = ""
        if ($null -ne $element) {
            $current = Get-ElementValue $element
        }
        [void][OCUWin32]::SendMessage($hwnd, $WM_SETTEXT, [IntPtr]::Zero, ($current + $text))
        return $true
    } catch {
        return $false
    }
}

function Get-VirtualKey([string]$key) {
    $normalized = $key.ToLowerInvariant()
    $map = @{
        "return" = 0x0D; "enter" = 0x0D; "tab" = 0x09; "escape" = 0x1B; "esc" = 0x1B
        "backspace" = 0x08; "back_space" = 0x08; "delete" = 0x2E; "space" = 0x20
        "left" = 0x25; "up" = 0x26; "right" = 0x27; "down" = 0x28
        "home" = 0x24; "end" = 0x23; "page_up" = 0x21; "prior" = 0x21; "page_down" = 0x22; "next" = 0x22
        "insert" = 0x2D; "printscreen" = 0x2C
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
        $symbols = @{
            ' ' = 0x20; ';' = 0xBA; '=' = 0xBB; ',' = 0xBC; '-' = 0xBD; '.' = 0xBE; '/' = 0xBF; '`' = 0xC0
            '[' = 0xDB; '\' = 0xDC; ']' = 0xDD; "'" = 0xDE; "+" = 0xBB; "*" = 0x38; "%" = 0x35; "(" = 0x39
            ")" = 0x30; "!" = 0x31; "@" = 0x32; "#" = 0x33; "$" = 0x34; "^" = 0x36; "&" = 0x37
            "_" = 0xBD; ":" = 0xBA; '"' = 0xDE; "<" = 0xBC; ">" = 0xBE; "?" = 0xBF; "{" = 0xDB; "}" = 0xDD
            "|" = 0xDC; "~" = 0xC0
        }
        if ($symbols.ContainsKey($normalized)) {
            return $symbols[$normalized]
        }
    }
    throw "Unsupported key: $key"
}

# Characters an application can receive as plain WM_CHAR input (no modifier state needed).
function Test-CharacterKey([string]$key) {
    if ($key.Length -ne 1) { return $false }
    $code = [int][char]$key
    return ($code -ge 0x20 -and $code -ne 0x7F)
}

# Splits 'ctrl+shift+s' into a main key and its modifiers. A bare '+' or a trailing '+' is the key
# itself, so 'ctrl++' works too.
function Split-KeyChord([string]$key) {
    $chord = @{ main = $key; shift = $false; control = $false; alt = $false; super = $false }
    while ($true) {
        $match = [regex]::Match($chord.main, '^(ctrl|control|shift|alt|super|win|cmd)\+(?<rest>.+)$', [System.Text.RegularExpressions.RegexOptions]::IgnoreCase)
        if (-not $match.Success) { break }
        switch ($match.Groups[1].Value.ToLowerInvariant()) {
            "ctrl" { $chord.control = $true }
            "control" { $chord.control = $true }
            "shift" { $chord.shift = $true }
            "alt" { $chord.alt = $true }
            "super" { $chord.super = $true }
            "win" { $chord.super = $true }
            "cmd" { $chord.super = $true }
        }
        $chord.main = $match.Groups['rest'].Value
    }
    return $chord
}

function Test-KeySupported([string]$key) {
    $chord = Split-KeyChord $key
    if ((Test-CharacterKey $chord.main) -and -not $chord.control -and -not $chord.alt -and -not $chord.super) {
        return
    }
    $null = Get-VirtualKey $chord.main
}

# Keys that need modifier state, navigation semantics or a real input queue.
function Send-Key([IntPtr]$hwnd, [string]$key) {
    $chord = Split-KeyChord $key
    $main = $chord.main
    $shift = $chord.shift
    $control = $chord.control
    $alt = $chord.alt
    $super = $chord.super
    Assert-OperationActive
    $inputWindow = Get-InputWindowHandle $hwnd
    $target = if ($inputWindow -ne $hwnd) { $inputWindow } else { Get-PostedKeyTarget $hwnd }
    if (-not $control -and -not $alt -and -not $super -and (Test-CharacterKey $main)) {
        # Plain characters reach hosted apps as character input; this is also what fixes '+' '*'
        # '=' and friends, which previously had no virtual-key mapping at all.
        $char = if ($shift) { $main.ToUpperInvariant() } else { $main }
        if (-not [OCUWin32]::PostMessage($target, $WM_CHAR, [IntPtr][int][char]$char, [IntPtr]::Zero)) { throw 'PostMessage character delivery failed' }
        Start-Sleep -Milliseconds 20
        return
    }
    $vk = Get-VirtualKey $main
    # Hosted content ignores posted key messages, so it needs real input; classic windows
    # receive posted messages at their focused child (or the root when no child is focused).
    if ($inputWindow -ne $hwnd) {
        if (-not $super -and (Test-WindowForeground $hwnd) -and [OCUWin32]::SendKeyChord($vk, $shift, $control, $alt)) {
            return
        }
        $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
        throw "Key '$key' cannot be delivered to this hosted application in the background; bring the window to the foreground and retry, or use an element action instead"
    }
    if ($shift -or $control -or $alt -or $super) {
        $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
        throw "Window messages cannot carry modifier state for '$key'; use a semantic control action or a page input channel"
    }
    if (-not [OCUWin32]::PostMessage($target, $WM_KEYDOWN, [IntPtr]$vk, [IntPtr]::Zero)) { throw 'PostMessage key delivery failed' }
    try { Start-Sleep -Milliseconds 25 }
    finally {
        if (-not [OCUWin32]::PostMessage($target, $WM_KEYUP, [IntPtr]$vk, [IntPtr]::Zero)) { throw 'PostMessage key release failed' }
    }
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
    $isPid = [int]::TryParse($normalized, [ref]$pidValue)
    $match = $null
    # A numeric PID is an identity, never a fallback title or executable name.
    if ($isPid) {
        $match = $windows | Where-Object { $_.Id -eq $pidValue } | Select-Object -First 1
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

    if (-not $NoLaunch -and (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_WINDOWS_ALLOW_APP_LAUNCH")) {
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
    return $windowList[0]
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
    return $windowList[0]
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

function Get-ProcessWindows([int]$processId) {
    return @([OCUWin32]::TopLevelWindows([uint32]$processId) | ForEach-Object { [IntPtr]$_ })
}

function Get-WindowHostedProcessId([IntPtr]$hwnd, [int]$hostProcessId) {
    if ([OCUWin32]::ClassNameOf($hwnd) -ne 'ApplicationFrameWindow') {
        return [int]$hostProcessId
    }
    Assert-WindowResponds $hwnd 'ApplicationFrameHost'
    try {
        $root = [Windows.Automation.AutomationElement]::FromHandle($hwnd)
        $condition = New-Object Windows.Automation.NotCondition (New-Object Windows.Automation.PropertyCondition ([Windows.Automation.AutomationElement]::ProcessIdProperty), $hostProcessId)
        $child = $root.FindFirst([Windows.Automation.TreeScope]::Descendants, $condition)
        if ($null -ne $child) {
            return [int]$child.Current.ProcessId
        }
    } catch {
    }
    return 0
}

function Get-WindowAppIdentity([IntPtr]$hwnd, [int]$hostProcessId) {
    $identityPid = Get-WindowHostedProcessId $hwnd $hostProcessId
    if ($identityPid -gt 0) {
        return [SDKApplicationIdentity]::ForProcess($identityPid)
    }
    $identity = [SDKApplicationIdentity]::ForProcess($hostProcessId)
    $frameHost = Join-Path ([Environment]::SystemDirectory) 'ApplicationFrameHost.exe'
    if ($identity -ceq ('win32:exe:' + $frameHost.ToLowerInvariant())) {
        $appID = [SDKApplicationIdentity]::ForWindow($hwnd)
        if ($appID -match '^[^\\/:]+![^\\/:]+$') {
            return 'win32:aumid:' + $appID.ToLowerInvariant()
        }
    }
    return $identity
}

# A window handle is the identity of a hosted application: ApplicationFrameHost owns the frame
# windows of every running UWP app, so Process.MainWindowHandle flips between them and cannot
# tell Calculator from Settings.
function Resolve-AppWindowHandle($process, [string]$identity, [long]$preferred = 0) {
    if ($preferred -ne 0) {
        $handle = [IntPtr][long]$preferred
        if ([OCUWin32]::IsAlive($handle) -and [OCUWin32]::OwnerProcessOf($handle) -eq [uint32]$process.Id) {
            return $handle
        }
    }
    $candidates = @(Get-ProcessWindows ([int]$process.Id))
    if ($candidates.Count -eq 0) {
        return [IntPtr][long]$process.MainWindowHandle
    }
    $frameWindows = @($candidates | Where-Object { [OCUWin32]::ClassNameOf($_) -eq 'ApplicationFrameWindow' })
    $pool = if ($frameWindows.Count -gt 0) { $frameWindows } else { $candidates }
    if (-not [string]::IsNullOrEmpty($identity)) {
        foreach ($handle in $pool) {
            if ((Get-WindowAppIdentity $handle ([int]$process.Id)) -ceq $identity) {
                return $handle
            }
        }
    }
    foreach ($handle in $pool) {
        if ([OCUWin32]::WindowTextOf($handle) -ceq $process.MainWindowTitle) {
            return $handle
        }
    }
    return $pool[0]
}

function Get-MainElement($process, [long]$windowHandle = 0) {
    if ($windowHandle -eq 0 -and $null -ne $script:TargetHwnd) { $windowHandle = [long]$script:TargetHwnd }
    $hwnd = if ($windowHandle -ne 0) { [IntPtr][long]$windowHandle } else { [IntPtr][long]$process.MainWindowHandle }
    if ($hwnd -ne [IntPtr]::Zero -and [OCUWin32]::IsAlive($hwnd)) {
        Assert-WindowResponds $hwnd $process.ProcessName
        if ($process.Hosted) { Assert-WindowResponds ([IntPtr]$process.ContentWindowHandle) $process.ProcessName }
        return [Windows.Automation.AutomationElement]::FromHandle($hwnd)
    }
    if ($windowHandle -ne 0) { throw 'The selected window is no longer available' }
    $condition = New-Object Windows.Automation.PropertyCondition ([Windows.Automation.AutomationElement]::ProcessIdProperty), $process.Id
    $children = [Windows.Automation.AutomationElement]::RootElement.FindAll([Windows.Automation.TreeScope]::Children, $condition)
    if ($children.Count -gt 0) {
        return $children.Item(0)
    }
    throw "No top-level UI Automation window is available for $($process.ProcessName). Run the Windows runtime in the signed-in desktop session."
}

function Get-WindowBounds($process, $element, [long]$windowHandle = 0) {
    if ($windowHandle -eq 0 -and $null -ne $script:TargetHwnd) { $windowHandle = [long]$script:TargetHwnd }
    $hwnd = if ($windowHandle -ne 0) { [IntPtr][long]$windowHandle } else { [IntPtr][long]$process.MainWindowHandle }
    if ($hwnd -ne [IntPtr]::Zero) {
        $fromWin32 = Get-WindowRectFrame $hwnd
        if ($null -ne $fromWin32) {
            return $fromWin32
        }
    }
    try {
        $rect = $element.Current.BoundingRectangle
        if (-not $rect.IsEmpty -and $rect.Width -gt 0 -and $rect.Height -gt 0) {
            return New-Frame $rect.X $rect.Y $rect.Width $rect.Height
        }
    } catch {
    }
    return $null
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

function Test-PasswordElement($element) {
    try { return ($element.Current.IsPassword -ne $false) } catch { return $true }
}

function Get-NameDigest([string]$name) {
    $hash = [Security.Cryptography.SHA256]::Create()
    try { [Convert]::ToBase64String($hash.ComputeHash([Text.Encoding]::UTF8.GetBytes($name))) }
    finally { $hash.Dispose() }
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

function Get-ElementRecord($element, [int]$index, $windowBounds, $TextLimit = $script:DefaultTextLimit) {
    $frame = Get-ElementFrame $element $windowBounds
    $fullName = Get-ElementString $element "Name"
    $runtimeId = @()
    try { $runtimeId = @($element.GetRuntimeId()) } catch {}
    [pscustomobject]@{
        index = $index
        runtimeId = $runtimeId
        automationId = Get-ElementString $element "AutomationId"
        identityName = $fullName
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
            identityName = $info.Name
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
    $state = @{ reasons = (New-Object System.Collections.Generic.HashSet[string]); scanned = 0; truncated = $false; limit = [math]::Max(64, [math]::Min($MaxNodes, 2500) * 4) }
    function Enqueue($node, [int]$depth, [string]$path, [bool]$inCollection) {
        if ($depth -gt $MaxDepth -or $state.scanned -ge $state.limit) { $state.truncated = $true; [void]$state.reasons.Add($(if ($depth -gt $MaxDepth) { 'depth' } else { 'nodes' })); return }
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
            if ($result.truncated) { $state.truncated = $true; [void]$state.reasons.Add($(if ($work.depth -ge $MaxDepth) { 'depth' } else { 'nodes' })) }
            for ($i = 0; $i -lt $result.children.Count; $i++) {
                Enqueue $result.children[$i] ($work.depth + 1) ($work.path + '/' + $i.ToString('D10')) $work.collection
            }
        } catch { $state.truncated = $true }
    }
    for ($i = 0; $i -lt 5; $i++) { if ($offsets[$i] -lt $queues[$i].Count) { $state.truncated = $true } }
    [pscustomobject]@{ nodes = @($selected | Sort-Object path); truncated = $state.truncated; reasons = @($state.reasons) }
}

function Render-Tree($element, $windowBounds, $TextLimit = $script:DefaultTextLimit, [int]$MaxTreeNodes = $script:AccessibilityTreeMaxNodeCount, [int]$MaxTreeDepth = $script:AccessibilityTreeMaxDepth, [int]$StartIndex = 0) {
    $paths = New-Object System.Collections.Generic.List[string]
    $records = New-Object System.Collections.Generic.List[object]
    $lines = New-Object System.Collections.Generic.List[string]
    $effectiveMaxTreeNodes = if ($MaxTreeNodes -gt 0) { $MaxTreeNodes } else { $script:AccessibilityTreeMaxNodeCount }
    $effectiveMaxTreeDepth = if ($MaxTreeDepth -gt 0) { $MaxTreeDepth } else { $script:AccessibilityTreeMaxDepth }
    $cache = New-TreeCacheRequest
    $scope = $cache.Activate()
    try {
        try { $element = $element.GetUpdatedCache($cache) } catch { }
        $plan = Get-PrioritizedTree $element $effectiveMaxTreeNodes $effectiveMaxTreeDepth
    } finally { $scope.Dispose() }
    $parents = @{}
    $truncated = New-Object System.Collections.Generic.HashSet[string]
    foreach ($reason in $plan.reasons) { [void]$truncated.Add($reason) }
    if ($plan.truncated -and $truncated.Count -eq 0) { [void]$truncated.Add('nodes') }
    foreach ($work in $plan.nodes) {
        Assert-OperationActive
        $depth = $work.depth
        $paths.Add([string]$work.path)
        $index = $StartIndex + $records.Count
        $record = Get-TreeRecord $work.node $index $windowBounds $TextLimit
        $parentPath = if ($work.path.Contains('/')) { $work.path.Substring(0, $work.path.LastIndexOf('/')) } else { $null }
        $parent = if ($null -ne $parentPath -and $parents.ContainsKey($parentPath)) { $parents[$parentPath] } else { -1 }
        $record | Add-Member -NotePropertyName parentIndex -NotePropertyValue $parent
        $parents[$work.path] = $index
        if ($null -ne $TextLimit -and ($record.identityName.Length -gt $TextLimit -or (Get-ElementValue $work.node $null).Length -gt $TextLimit)) { [void]$truncated.Add('text') }
        $records.Add($record)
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
        truncated = @($truncated)
        paths = $paths.ToArray()
        records = $records.ToArray()
        lines = $lines.ToArray()
    }
}

function Test-WindowCaptureBounds($bounds, [IntPtr]$hwnd) {
    if ($null -eq $bounds -or $hwnd -eq [IntPtr]::Zero) { return $false }
    foreach ($value in @($bounds.x, $bounds.y, $bounds.width, $bounds.height)) {
        if ([double]::IsNaN([double]$value) -or [double]::IsInfinity([double]$value)) { return $false }
    }
    if ($bounds.width -lt 1 -or $bounds.height -lt 1 -or $bounds.width * $bounds.height -gt 16000000) { return $false }
    if (-not [OCUWin32]::IsWindowVisible($hwnd) -or [OCUWin32]::IsIconic($hwnd)) { return $false }
    $current = Get-WindowRectFrame $hwnd
    return $null -ne $current -and $current.x -eq $bounds.x -and $current.y -eq $bounds.y -and
        $current.width -eq $bounds.width -and $current.height -eq $bounds.height
}

function Capture-WindowPngBase64($bounds, [IntPtr]$hwnd, $popups = @()) {
    if (-not (Test-WindowCaptureBounds $bounds $hwnd) -or -not (Test-CapturableFrame $bounds)) {
        return $null
    }
    $bitmap = $null
    $graphics = $null
    $stream = $null
    try {
        $bitmap = New-Object System.Drawing.Bitmap ([int][math]::Round($bounds.width)), ([int][math]::Round($bounds.height))
        $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
        Assert-InputWindowBounds $hwnd $bounds
        # PW_RENDERFULLCONTENT captures the requested HWND even when occluded.
        # Never substitute desktop pixels on failure: they may belong to another app.
        # The bridge process has a 30-second timeout for unresponsive renderers.
        $hdc = $graphics.GetHdc()
        try {
            if (-not [OCUWin32]::PrintWindow($hwnd, $hdc, 2)) { return $null }
        } finally { $graphics.ReleaseHdc($hdc) }
        Assert-InputWindowBounds $hwnd $bounds
        # Draw open popups (menus, dropdowns) where they sit over the window, bottom of the z-order first. Each is
        # captured from its own HWND, so pixels from unrelated windows are still never included.
        $popupList = @($popups)
        for ($i = $popupList.Count - 1; $i -ge 0; $i--) {
            $popupHwnd = [IntPtr]$popupList[$i].MainWindowHandle
            $popupFrame = Get-VisiblePopupFrame $popupHwnd
            if ($null -eq $popupFrame -or -not (Test-WindowCaptureBounds $popupFrame $popupHwnd) -or
                [OCUWin32]::OwnerProcessOf($popupHwnd) -ne [uint32]$popupList[$i].HostProcessId) { continue }
            Assert-WindowResponds $popupHwnd 'popup'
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
        $className = [OCUWin32]::ClassNameOf($(if ($script:TargetHwnd) { [IntPtr][long]$script:TargetHwnd } else { $process.MainWindowHandle }))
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

function Resolve-OperationWindow($process, $operation) {
    if ($operation.expected_pid -and [int]$operation.expected_pid -ne [int]$process.Id) {
        throw 'staleSnapshot: Target process/window changed; the observed application has restarted; get_app_state is required'
    }
    $hwnd = if ($operation.windowHandle) { [IntPtr][long]$operation.windowHandle } else { [IntPtr][long]$process.MainWindowHandle }
    $owner = if ($process.Hosted) { $process.HostProcessId } else { $process.Id }
    if (($process.Hosted -or $process.ModalOwner) -and $hwnd -ne $process.MainWindowHandle) {
        throw 'staleSnapshot: Target process/window changed; run get_app_state before acting.'
    }
    if ($operation.windowHandle -and (-not [OCUWin32]::IsAlive($hwnd) -or [OCUWin32]::OwnerProcessOf($hwnd) -ne [uint32]$owner)) {
        throw 'staleSnapshot: Target process/window changed; the observed window is no longer owned by the application; get_app_state is required'
    }
    return $hwnd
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
    $script:TargetHwnd = [long]$process.MainWindowHandle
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
            if ($null -eq $popupFrame -or -not (Test-WindowCaptureBounds $popupFrame $popupHwnd) -or
                [OCUWin32]::OwnerProcessOf($popupHwnd) -ne [uint32]$popupList[$i].HostProcessId) { continue }
            Assert-WindowResponds $popupHwnd 'popup'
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
        Assert-WindowResponds ([IntPtr][long]$record.windowHandle) $process.ProcessName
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

function Get-CurrentPatternOrNull($element, $pattern) {
    try {
        return $element.GetCurrentPattern($pattern)
    } catch {
        return $null
    }
}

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
    # A scroll pattern that currently has nothing to scroll is a no-op for a real wheel too, not a failure.
    try {
        if ($vertical -ne [Windows.Automation.ScrollAmount]::NoAmount -and -not $scroll.Current.VerticallyScrollable) { return $true }
        if ($horizontal -ne [Windows.Automation.ScrollAmount]::NoAmount -and -not $scroll.Current.HorizontallyScrollable) { return $true }
    } catch {
    }
    $repeat = [math]::Max(1, [int][math]::Ceiling($pages))
    for ($i = 0; $i -lt $repeat; $i++) {
        Assert-OperationActive
        try {
            $scroll.Scroll($horizontal, $vertical)
        } catch {
            throw "ScrollPattern failed after $i completed page calls; scrolling may already have occurred. Run get_app_state before retrying. No wheel fallback was sent."
        }
        Start-Sleep -Milliseconds 40
    }
    return $true
}

function Find-TextEntryElement($process) {
    $root = Get-MainElement $process
    try {
        $focused = [Windows.Automation.AutomationElement]::FocusedElement
        if ($null -ne $focused -and $focused.Current.ProcessId -eq $process.Id) {
            $focusedValue = Get-CurrentPatternOrNull $focused ([Windows.Automation.ValuePattern]::Pattern)
            if ($null -ne $focusedValue -and -not $focusedValue.Current.IsReadOnly) {
                if (-not $script:TargetHwnd) { return $focused }
                $ancestor = $focused
                while ($null -ne $ancestor) {
                    if ($ancestor.Equals($root)) { return $focused }
                    $ancestor = [Windows.Automation.TreeWalker]::RawViewWalker.GetParent($ancestor)
                }
            }
        }
    } catch {
    }

    foreach ($element in (Get-AllElements $root)) {
        $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -eq $valuePattern -or $valuePattern.Current.IsReadOnly) {
            continue
        }
        $controlType = Get-ElementControlTypeName $element
        if ($controlType -like "*Edit*" -or $controlType -like "*Document*") {
            return $element
        }
    }

    foreach ($element in (Get-AllElements $root)) {
        $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -ne $valuePattern -and -not $valuePattern.Current.IsReadOnly) {
            return $element
        }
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
    if (Test-TextWindowHandleCandidate $process $preferredElement) {
        return Get-NativeWindowHandle $preferredElement
    }

    $root = Get-MainElement $process
    foreach ($element in (Get-AllElements $root)) {
        if (-not (Test-TextWindowHandleCandidate $process $element)) {
            continue
        }
        $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -ne $valuePattern -and -not $valuePattern.Current.IsReadOnly) {
            return Get-NativeWindowHandle $element
        }
    }

    foreach ($element in (Get-AllElements $root)) {
        if (Test-TextWindowHandleCandidate $process $element) {
            return Get-NativeWindowHandle $element
        }
    }

    return [IntPtr]::Zero
}

function Invoke-TypeText($process, [string]$text, [bool]$AllowFocusFallback = $true) {
    $element = Find-TextEntryElement $process
    $targetHwnd = Find-TextEntryWindowHandle $process $element
    if ($targetHwnd -ne [IntPtr]::Zero -and (Send-TextToEditHandle $targetHwnd $text $element)) {
        return $true
    }

    if ($null -ne $element) {
        $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
        if ($null -ne $valuePattern -and -not $valuePattern.Current.IsReadOnly) {
            # Writing into the element that already owns the caret does not move focus, so it stays
            # enabled without opting in. Reaching an unfocused control can still activate the app,
            # so that path keeps requiring OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK=1.
            $alreadyFocused = $false
            try {
                $focused = [Windows.Automation.AutomationElement]::FocusedElement
                $alreadyFocused = $null -ne $focused -and $focused.Equals($element)
            } catch {
            }
            if (-not $alreadyFocused) {
                if (-not $AllowFocusFallback -or -not (Test-EnvFlagEnabled "OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK")) {
                    # Nothing has been typed yet: reporting an uncertain ("possible") effect here would force the
                    # caller to discard the whole session even though the target never received any input.
                    $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                    $script:sdkEffect = 'none'
                    throw "UIA ValuePattern text fallback is disabled by default because it may bring the target app to the foreground; set OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK=1 to enable it."
                }
            }
            $current = ""
            try { $current = [string]$valuePattern.Current.Value } catch {}
            $script:SDKDelivery = 'accessibility'
            $valuePattern.SetValue($current + $text)
            return $true
        }
    }
    return $false
}

function Invoke-Operation($process, $operation, $element) {
    $hwnd = if ($null -ne $operation.windowHandle -and [long]$operation.windowHandle -ne 0) { [IntPtr][long]$operation.windowHandle } else { [IntPtr][long]$process.MainWindowHandle }
    $windowBounds = $operation.windowBounds
    switch ($operation.tool) {
        "click" {
            $clickMethod = [string]$operation.click_method
            if ([string]::IsNullOrWhiteSpace($clickMethod)) { $clickMethod = "auto" }

            if ($clickMethod -eq "accessibility") {
                if ($null -eq $element) {
                    $script:sdkCode = 'INVALID_ARGUMENT'
                    $script:sdkEffect = 'none'
                    throw "click_method 'accessibility' requires element_index"
                }
                if ($operation.mouse_button -eq "right" -or $operation.mouse_button -eq "middle") {
                    $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                    $script:sdkEffect = 'none'
                    throw "click_method 'accessibility' does not support mouse_button '$($operation.mouse_button)'"
                }
                $script:SDKDelivery = 'accessibility'
                if (-not (Invoke-PreferredClick $element)) {
                    $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                    $script:sdkEffect = 'none'
                    throw "click_method 'accessibility' could not click the requested element"
                }
            } elseif ($clickMethod -eq "app_post") {
                if ($null -ne $operation.element -and $null -ne $operation.element.frame) {
                    $point = Get-ScreenPoint $operation.element.frame $windowBounds
                } else {
                    $point = [pscustomobject]@{
                        x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                        y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                    }
                }
                Send-MouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds
            } elseif ($clickMethod -eq "global") {
                $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                $script:sdkEffect = 'none'
                throw "click_method 'global' is not supported on Windows"
            } elseif ($clickMethod -eq "sky_click") {
                $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                $script:sdkEffect = 'none'
                throw "click_method 'sky_click' is not supported on Windows"
            } elseif ($clickMethod -eq "auto") {
                $handled = $false
                if ($null -ne $element -and $operation.mouse_button -ne "right" -and $operation.mouse_button -ne "middle") {
                    # A double click is a semantic activation for hosted content: invoking twice would toggle or
                    # repeat the control's action instead of activating it.
                    $hostedContent = (Get-InputWindowHandle $hwnd) -ne $hwnd
                    $handled = ($operation.click_count -eq 1 -or $hostedContent) -and (Invoke-PreferredClick $element)
                }
                if ($handled) { $script:SDKDelivery = 'accessibility' } else {
                    if ($null -ne $operation.element -and $null -ne $operation.element.frame) {
                        $point = Get-ScreenPoint $operation.element.frame $windowBounds
                    } else {
                        $point = [pscustomobject]@{
                            x = [int][math]::Round($windowBounds.x + [double]$operation.x)
                            y = [int][math]::Round($windowBounds.y + [double]$operation.y)
                        }
                    }
                    Send-MouseClick $hwnd $point.x $point.y $operation.mouse_button ([int]$operation.click_count) $windowBounds
                }
            } else {
                $script:sdkCode = 'INVALID_ARGUMENT'
                $script:sdkEffect = 'none'
                throw "Invalid click_method '$clickMethod'"
            }
        }
        "perform_secondary_action" {
            if ($null -eq $element) {
                $script:sdkCode = 'INVALID_ARGUMENT'
                $script:sdkEffect = 'none'
                throw "unknown element_index '$($operation.element.index)'"
            }
            $script:SDKDelivery = 'accessibility'
            Invoke-SecondaryAction $element $operation.action
        }
        "scroll" {
            $handled = $false
            if ($null -ne $element) {
                $handled = Invoke-Scroll $element $operation.direction ([double]$operation.pages)
                if (-not $handled) {
                    $scrollable = Get-ScrollableAncestor $element
                    if ($null -ne $scrollable) {
                        $handled = Invoke-Scroll $scrollable $operation.direction ([double]$operation.pages)
                    }
                }
            }
            if ($handled) { $script:SDKDelivery = 'accessibility' } else {
                if ((Get-InputWindowHandle $hwnd) -ne $hwnd) {
                    $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                    $script:sdkEffect = 'none'
                    throw "Scrolling cannot be delivered to this hosted application while it is in the background and the target exposes no ScrollPattern; observe a scrollable element or bring the window to the foreground"
                }
                $frame = if ($null -ne $operation.element) { $operation.element.frame } else { New-Frame 0 0 $windowBounds.width $windowBounds.height }
                $point = Get-ScreenPoint $frame $windowBounds
                Send-Scroll $hwnd $point.x $point.y $operation.direction ([double]$operation.pages) $windowBounds
            }
        }
        "drag" {
            Send-Drag $hwnd ([int][math]::Round($windowBounds.x + [double]$operation.from_x)) ([int][math]::Round($windowBounds.y + [double]$operation.from_y)) ([int][math]::Round($windowBounds.x + [double]$operation.to_x)) ([int][math]::Round($windowBounds.y + [double]$operation.to_y))
        }
        "type_text" {
            if (-not (Invoke-TypeText $process $operation.text ($operation.allowFocusFallback -ne $false))) {
                Send-Text $hwnd $operation.text
            }
        }
        "press_key" {
            Send-Key $hwnd $operation.key
        }
        "set_value" {
            if ($null -eq $element) { throw "unknown element_index '$($operation.element.index)'" }
            $valuePattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
            if ($null -eq $valuePattern) {
                throw "Cannot set a value for an element that is not settable"
            }
            $script:SDKDelivery = 'accessibility'
            Invoke-VerifiedSetValue $valuePattern ([string]$operation.value)
        }
        default {
            throw "unsupportedTool(`"$($operation.tool)`")"
        }
    }
}

# Read the operation file as UTF-8 explicitly. Windows PowerShell 5.1's
# Get-Content defaults to the system ANSI code page (e.g. GBK on Chinese
# systems) for files without a BOM, which corrupts non-ASCII input such as
# Chinese text passed to set_value/type_text.
if ($DefinitionsOnly) { return }
$operationJson = [System.IO.File]::ReadAllText($OperationPath, [System.Text.Encoding]::UTF8)
$operation = $operationJson | ConvertFrom-Json

try {
    if ($operation.tool -eq "list_apps") {
        $response = [pscustomobject]@{ ok = $true; text = (List-Apps) }
    } elseif ($operation.tool -eq "list_windows") {
        $response = [pscustomobject]@{ ok = $true; text = (List-Windows ([string]$operation.app)) }
    } elseif ($operation.tool -eq "get_app_state") {
        $observation = Resolve-ObservationOptions $operation
        $response = [pscustomobject]@{ ok = $true; snapshot = (Build-Snapshot $operation.app (Resolve-TextLimit $operation.text_limit) ([int]$operation.max_tree_nodes) ([int]$operation.max_tree_depth) $observation.include_ax $observation.include_screenshot ([long]$operation.window_id)) }
    } else {
        # Act on the window the caller observed (window_id), not whichever window of the app is now on top.
        $process = if ([long]$operation.window_id -gt 0) { Resolve-WindowById $operation.app ([long]$operation.window_id) } else { Resolve-App $operation.app }
        $hwnd = Resolve-OperationWindow $process $operation
        if ($hwnd -ne $process.MainWindowHandle) {
            $process = Resolve-WindowById $operation.app ([long]$hwnd)
        }
        if ($process.Enabled -eq $false) { throw "Target window is disabled and no active modal window was found; observe the app again before input." }
        if ($null -ne $process.ModalOwner) { Assert-InputAllowed $process.ModalOwner }
        Assert-InputAllowed $process
        # Before anything is sent: input posted to a hung window waits in its queue and lands whenever it recovers.
        Assert-WindowResponds $hwnd $process.ProcessName
        if ($process.Hosted) { Assert-WindowResponds ([IntPtr]$process.ContentWindowHandle) $process.ProcessName }
        if ($process.Hosted -and $operation.tool -eq "press_key") {
            throw "Posted keys to a hosted app frame are unsupported."
        }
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

        if ($null -ne $process.ModalOwner -and $process.WindowClass -eq "#32770") {
            $script:OwnedDialog = $process.MainWindowHandle
        }
        $script:TargetHwnd = $hwnd
        $operation | Add-Member -NotePropertyName windowHandle -NotePropertyValue ([long]$hwnd) -Force
        $operation | Add-Member -NotePropertyName windowBounds -NotePropertyValue $windowBounds -Force
        Invoke-Operation $process $operation $element

        Start-Sleep -Milliseconds 120
        try {
            $response = [pscustomobject]@{ ok = $true; snapshot = (Build-Snapshot $operation.app -WindowId ([long]$operation.window_id) -FallBackToApp) }
        } catch {
            $response = [pscustomobject]@{ ok = $true; observationError = $_.Exception.Message }
        }
    }
} catch {
    $message = $_.Exception.Message
    if (-not [string]::IsNullOrWhiteSpace($_.ScriptStackTrace)) {
        $message = "$message at $($_.ScriptStackTrace)"
    }
    $response = [pscustomobject]@{ ok = $false; error = $message }
}

$response | ConvertTo-Json -Depth 50 -Compress
