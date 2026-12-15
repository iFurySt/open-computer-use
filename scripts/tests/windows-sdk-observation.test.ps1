param([Parameter(Mandatory = $true)][string]$RuntimePath)
$ErrorActionPreference = 'Stop'

# Parse every embedded bridge script without loading Windows-only dependencies.
$directory = Split-Path (Resolve-Path $RuntimePath).Path
foreach ($name in @('runtime.ps1', 'sdk.ps1', 'sdk_apps.ps1')) {
    $tokens = $null; $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseFile((Join-Path $directory $name), [ref]$tokens, [ref]$errors)
    if ($errors.Count) { throw ($errors | Out-String) }
    if ($name -eq 'sdk.ps1') { $sdk = $ast }
}
$functions = $sdk.FindAll({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
    $node.Name -in @('Observe-SDK', 'Get-SDKActions', 'Get-SDKSecondaryActions', 'Get-SDKRunningTargets', 'Get-SDKWindowCandidates',
                     'Get-SDKAppWindows', 'Get-SDKWindowInfo')
}, $true)
if ($functions.Count -ne 7) { throw 'Production SDK observation functions missing' }
foreach ($function in $functions) { Invoke-Expression $function.Extent.Text }

Add-Type @'
public static class OCUWin32 {
    public static long[] Windows = new long[0];
    public static long[] AllTopLevelWindows() { return Windows; }
    public static uint OwnerProcessOf(System.IntPtr hwnd) { return 42; }
    public static string ClassNameOf(System.IntPtr hwnd) {
        return hwnd.ToInt64() >= 200 ? "ApplicationFrameWindow" : "FixtureWindow";
    }
    public static string WindowTextOf(System.IntPtr hwnd) { return "Fixture " + hwnd.ToInt64(); }
}
'@
function Assert($condition, $message) { if (-not $condition) { throw $message } }
function Resolve-SDKTarget($target) { $script:TargetHwnd = $target.hwnd; [pscustomobject]@{ Id = 42 } }
$script:started = [datetime]'2026-12-11T00:00:00Z'
$script:mainWindow = 123
function Get-Process($Id) { [pscustomobject]@{ Id = $Id; MainWindowHandle = $script:mainWindow; StartTime = $script:started } }
function Get-ProcessWindows($Id) { [OCUWin32]::Windows | ForEach-Object { [IntPtr]$_ } }
function Get-WindowRectFrame($hwnd) {
    if ($hwnd.ToInt64() -eq 101) { return @{ width = 1; height = 1 } }
    return @{ width = 300; height = 200 }
}
function Get-SDKTarget($process, $hwnd) {
    $identity = if ($hwnd -ge 200) { "fixture.frame.$hwnd" } else { 'fixture.classic' }
    @{ pid = $process.Id; hwnd = $hwnd; identity = $identity; title = "Fixture $hwnd"; started = $script:started.ToUniversalTime().Ticks.ToString() }
}
[OCUWin32]::Windows = @(123)
$target = Get-SDKTarget (Get-Process 42) 123
function Get-MainElement($process, $hwnd) { 'root' }
function Get-WindowBounds($process, $root, $hwnd) { @{ x = 0; y = 0; width = 300; height = 200 } }
function Resolve-TextLimit($limit) { 500 }
function Render-Tree($root, $bounds, $limit, $nodes, $depth) {
    $script:treeCalls++
    @{ records = @([pscustomobject]@{
        index = 7; parentIndex = -1; controlType = 'Button'; name = 'Target'; value = ''
        actions = @('Invoke'); frame = @{ x = 10; y = 20; width = 30; height = 40 }
    }); truncated = @('maxNodes') }
}
function Get-SDKCapture($process) { $script:captureCalls++; @{ status = 'available'; image = @{ dataBase64 = 'cG5n' } } }

foreach ($payload in @('{}', '{"includeAX":true,"includeScreenshot":true}',
                       '{"includeAX":false,"includeScreenshot":true}', '{"includeAX":true,"includeScreenshot":false}')) {
    $options = $payload | ConvertFrom-Json
    $script:treeCalls = 0; $script:captureCalls = 0
    $snapshot = Observe-SDK $target $options
    $wantTree = $options.includeAX -ne $false
    $wantCapture = $options.includeScreenshot -ne $false
    Assert ($script:treeCalls -eq [int]$wantTree -and $script:captureCalls -eq [int]$wantCapture) "Disabled SDK collector executed: $payload"
    Assert ($snapshot.window.title -eq 'Fixture 123' -and $snapshot.target.hwnd -eq 123 -and $snapshot.bounds.width -eq 300) 'SDK window metadata changed'
    if ($wantTree) {
        Assert ($snapshot.tree.status -eq 'available' -and $snapshot.tree.elements.Count -eq 1) 'SDK tree missing'
        $element = $snapshot.tree.elements[0]
        Assert ($element.id -eq '7' -and $element.name -eq 'Target' -and 'click' -in $element.actions) 'SDK element actions or identity missing'
        Assert ($snapshot.references['7'].index -eq 7 -and $snapshot.tree.truncated[0] -eq 'maxNodes') 'SDK references or truncation missing'
    } else {
        Assert ($snapshot.tree.status -eq 'unavailable' -and $snapshot.tree.reason.code -eq 'OBSERVATION_NOT_REQUESTED') 'SDK omitted-tree reason changed'
        Assert ($snapshot.references.Count -eq 0 -and $null -eq $snapshot.tree.elements) 'SDK retained omitted tree references'
    }
    if ($wantCapture) {
        Assert ($snapshot.screenshot.status -eq 'available' -and $snapshot.screenshot.image.dataBase64 -eq 'cG5n') 'SDK capture missing'
    } else {
        Assert ($snapshot.screenshot.status -eq 'unavailable' -and $snapshot.screenshot.reason.code -eq 'CAPTURE_NOT_REQUESTED') 'SDK omitted-capture reason changed'
    }
}
Write-Output 'Embedded bridge syntax and production SDK observation modes passed (instrumented dependencies).'

$script:mainWindow = 101
[OCUWin32]::Windows = @(101, 102)
$targets = @(Get-SDKRunningTargets)
Assert ($targets.Count -eq 1 -and $targets[0].hwnd -eq 102) 'A 1x1 main window displaced a usable window'

[OCUWin32]::Windows = @(102)
$targets = @(Get-SDKRunningTargets)
Assert ($targets.Count -eq 1 -and $targets[0].hwnd -eq 102) 'A main window outside the visible candidates was selected'

[OCUWin32]::Windows = @(101)
Assert (@(Get-SDKRunningTargets).Count -eq 0) 'A process with only a 1x1 window was exposed as a target'

$script:mainWindow = 103
[OCUWin32]::Windows = @(102, 103)
$targets = @(Get-SDKRunningTargets)
Assert ($targets.Count -eq 1 -and $targets[0].hwnd -eq 103) 'A usable main window lost its preference'

[OCUWin32]::Windows = @(103, 201, 202)
$targets = @(Get-SDKRunningTargets)
Assert ($targets.Count -eq 2 -and 201 -in $targets.hwnd -and 202 -in $targets.hwnd) 'Distinct hosted applications lost their frame windows'

Write-Output 'Windows SDK discovery selected usable windows and preserved distinct hosted targets.'

$script:mainWindow = 101
[OCUWin32]::Windows = @(101, 123, 124)
$target = Get-SDKTarget (Get-Process 42) 123
$windows = @(Get-SDKAppWindows $target | ForEach-Object { Get-SDKWindowInfo $_ 'first-session' })
Assert ($windows.Count -eq 2 -and $windows[1].title -eq 'Fixture 124') 'Window listing exposed an invalid or missing candidate'
$selected = Observe-SDK $target @{ appSessionId = 'first-session'; windowId = $windows[1].id; includeScreenshot = $false }
Assert ($selected.window.id -ceq $windows[1].id -and $selected.target.hwnd -eq 124) 'Explicit observation used the wrong window'

function Assert-Unavailable($target, $sessionId, $windowId) {
    try {
        $script:sdkCode = $null
        $null = Observe-SDK $target @{ appSessionId = $sessionId; windowId = $windowId }
    } catch {
        Assert ($script:sdkCode -eq 'TARGET_UNAVAILABLE') 'Expected a target error before observation'
        return
    }
    throw 'Unavailable or foreign window ID unexpectedly resolved'
}
Assert-Unavailable $target 'second-session' $windows[1].id
[OCUWin32]::Windows = @(123)
Assert-Unavailable $target 'first-session' $windows[1].id
[OCUWin32]::Windows = @(101, 124)
$fallback = Observe-SDK $target @{ appSessionId = 'first-session'; includeScreenshot = $false }
Assert ($fallback.window.id -ceq $windows[1].id -and $fallback.target.hwnd -eq 124) 'Default observation did not fall back to the remaining candidate'
