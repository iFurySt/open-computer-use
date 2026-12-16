$ErrorActionPreference = 'Stop'
$OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
$script:sdkCode = 'INVALID_ARGUMENT'
$script:sdkEffect = 'none'

function Get-SDKTarget($process, [long]$windowHandle) {
    $title = [OCUWin32]::WindowTextOf([IntPtr][long]$windowHandle)
    # ApplicationFrameHost is a shared host with no useful name of its own; the hosted app is the app.
    $name = if ($process.ProcessName -eq 'ApplicationFrameHost' -and -not [string]::IsNullOrWhiteSpace($title)) { $title } else { $process.ProcessName }
    [pscustomobject]@{ pid = [int]$process.Id; started = $process.StartTime.ToUniversalTime().Ticks.ToString(); hwnd = [long]$windowHandle; name = $name; title = $title; identity = (Get-WindowAppIdentity ([IntPtr][long]$windowHandle) ([int]$process.Id)) }
}
function Resolve-SDKTarget($target) {
    $process = Get-Process -Id ([int]$target.pid) -ErrorAction Stop
    $hwnd = [IntPtr][long]$target.hwnd
    if ($process.StartTime.ToUniversalTime().Ticks.ToString() -ne $target.started -or [long]$target.hwnd -eq 0 -or -not [OCUWin32]::IsAlive($hwnd) -or [OCUWin32]::OwnerProcessOf($hwnd) -ne [uint32]$process.Id) {
        $script:sdkCode = 'STALE_SNAPSHOT'
        throw 'Application process or window changed'
    }
    $script:TargetHwnd = [long]$target.hwnd
    if ($target.identity -and (Get-SDKTarget $process ([long]$target.hwnd)).identity -cne $target.identity) {
        $script:sdkCode = 'STALE_SNAPSHOT'
        throw 'Hosted application identity changed'
    }
    return $process
}
function Get-SDKCapture($process) {
    try {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class SDKWindowCapture {
    [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr hwnd, IntPtr hdc, uint flags);
}
'@
        $bounds = Get-WindowRectFrame ([IntPtr][long]$script:TargetHwnd)
        if ($null -eq $bounds -or $bounds.width -le 0 -or $bounds.height -le 0 -or $bounds.width * $bounds.height -gt 16000000) { throw 'Invalid window capture dimensions' }
        $bitmap = New-Object System.Drawing.Bitmap ([int]$bounds.width), ([int]$bounds.height)
        try {
            $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
            try {
                $hdc = $graphics.GetHdc()
                try { if (-not [SDKWindowCapture]::PrintWindow([IntPtr][long]$script:TargetHwnd, $hdc, 2)) { throw 'Window did not provide an image' } }
                finally { $graphics.ReleaseHdc($hdc) }
            } finally { $graphics.Dispose() }
            $stream = New-Object System.IO.MemoryStream
            try {
                $bitmap.Save($stream, [System.Drawing.Imaging.ImageFormat]::Png)
                return @{ status = 'available'; image = @{ mimeType = 'image/png'; width = $bitmap.Width; height = $bitmap.Height; dataBase64 = [Convert]::ToBase64String($stream.ToArray()) } }
            } finally { $stream.Dispose() }
        } finally { $bitmap.Dispose() }
    } catch { return @{ status = 'unavailable'; reason = @{ code = 'CAPTURE_FAILED'; message = $_.Exception.Message } } }
}
function Get-SDKActions($record) {
    $actions = @()
    if ($null -ne $record.frame -or @($record.actions | Where-Object { $_ -in @('Invoke', 'Select', 'Toggle') }).Count -gt 0) { $actions += 'click' }
    if ($null -ne $record.frame -or 'Scroll' -in $record.actions) { $actions += 'scroll' }
    if ('SetValue' -in $record.actions) { $actions += 'setValue' }
    if (@(Get-SDKSecondaryActions $record).Count -gt 0) { $actions += 'performSecondaryAction' }
    return $actions
}
function Get-SDKSecondaryActions($record) {
    foreach ($name in $record.actions) {
        if ($name -in @('Invoke', 'Toggle', 'Select', 'Expand', 'Collapse', 'ScrollIntoView')) { @{ id = $name; label = $name } }
    }
}
function Get-SDKWindowCandidates($process, $handles) {
    $handles = @($handles | Where-Object {
        $bounds = Get-WindowRectFrame $_
        $null -ne $bounds -and $bounds.width -gt 1 -and $bounds.height -gt 1
    })
    $frames = @($handles | Where-Object { [OCUWin32]::ClassNameOf($_) -eq 'ApplicationFrameWindow' })
    if ($frames.Count -gt 0) { return $frames }
    if ($handles.Count -eq 0) { return }
    $main = [IntPtr][long]$process.MainWindowHandle
    if ($main -in $handles) {
        return @($main) + @($handles | Where-Object { $_ -ne $main })
    }
    return $handles
}

function Get-SDKAppWindows($target) {
    $process = Get-Process -Id ([int]$target.pid) -ErrorAction SilentlyContinue
    if ($null -eq $process -or $process.StartTime.ToUniversalTime().Ticks.ToString() -ne $target.started) {
        $script:sdkCode = 'TARGET_UNAVAILABLE'
        throw 'Application process is no longer running'
    }
    foreach ($handle in (Get-SDKWindowCandidates $process @(Get-ProcessWindows $process.Id))) {
        try { $candidate = Get-SDKTarget $process ([long]$handle) } catch { continue }
        if ([string]$candidate.identity -ceq [string]$target.identity) { $candidate }
    }
}

function Get-SDKWindowInfo($target, [string]$appSessionId) {
    $peerKey = "$($target.pid)|$($target.started)|$($target.hwnd)"
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $id = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes("$appSessionId|$peerKey"))).Replace('-', '')
        $peer = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($peerKey))).Replace('-', '')
    } finally { $sha.Dispose() }
    @{ id = $id; title = $target.title; coordinationId = $peer }
}

function Get-SDKRunningTargets {
    $targets = @()
    $seen = @{}
    $byProcess = @{}
    foreach ($raw in ([OCUWin32]::AllTopLevelWindows())) {
        $handle = [IntPtr][long]$raw
        $owner = [int][OCUWin32]::OwnerProcessOf($handle)
        if ($owner -le 0) { continue }
        if (-not $byProcess.ContainsKey($owner)) { $byProcess[$owner] = New-Object System.Collections.Generic.List[IntPtr] }
        $byProcess[$owner].Add($handle)
    }
    foreach ($processId in $byProcess.Keys) {
        $process = Get-Process -Id $processId -ErrorAction SilentlyContinue
        if ($null -eq $process) { continue }
        foreach ($handle in (Get-SDKWindowCandidates $process $byProcess[$processId])) {
            try { $target = Get-SDKTarget $process ([long]$handle) } catch { continue }
            $key = "$($target.pid)|$($target.identity)"
            if ($seen.ContainsKey($key)) { continue }
            $seen[$key] = $true
            $targets += $target
            if ([OCUWin32]::ClassNameOf($handle) -ne 'ApplicationFrameWindow') { break }
        }
    }
    # A detached CoreWindow can appear alongside the frame for the same app.
    # Keep the window owned by the app and use the frame's display name.
    $duplicateFrames = @{}
    foreach ($group in ($targets | Where-Object { $_.identity -like 'win32:aumid:*' } | Group-Object identity)) {
        if ($group.Count -ne 2) { continue }
        $frame = $group.Group | Where-Object { [OCUWin32]::ClassNameOf([IntPtr][long]$_.hwnd) -eq 'ApplicationFrameWindow' }
        $core = $group.Group | Where-Object { [OCUWin32]::ClassNameOf([IntPtr][long]$_.hwnd) -eq 'Windows.UI.Core.CoreWindow' }
        if ($frame -and $core -and $frame.title -ceq $core.title) {
            $core.name = $frame.name
            $duplicateFrames[$frame.hwnd] = $true
        }
    }
    return @($targets | Where-Object { -not $duplicateFrames.ContainsKey($_.hwnd) })
}
function Observe-SDK($target, $options) {
    $candidates = @(Get-SDKAppWindows $target)
    $selected = $null
    if ($options.windowId) {
        foreach ($candidate in $candidates) {
            if ((Get-SDKWindowInfo $candidate $options.appSessionId).id -ceq $options.windowId) {
                $selected = $candidate
                break
            }
        }
    } elseif ($candidates.Count -gt 0) {
        $selected = $candidates | Where-Object { $_.hwnd -eq $target.hwnd } | Select-Object -First 1
        if ($null -eq $selected) { $selected = $candidates[0] }
    }
    if ($null -eq $selected) {
        $script:sdkCode = 'TARGET_UNAVAILABLE'
        throw 'No matching window is available in this application session'
    }
    $process = Resolve-SDKTarget $selected
    $hwnd = [long]$script:TargetHwnd
    $root = Get-MainElement $process $hwnd
    $bounds = Get-WindowBounds $process $root $hwnd
    $rendered = if ($options.includeAX -eq $false) { @{ records = @(); truncated = @() } } else { Render-Tree $root $bounds (Resolve-TextLimit $options.textLimit) $options.maxTreeNodes $options.maxTreeDepth }
    $elements = @()
    $references = @{}
    foreach ($record in $rendered.records) {
        $id = $record.index.ToString()
        $wire = @{ id = $id; role = $record.controlType; name = $record.name; value = $record.value; actions = @(Get-SDKActions $record); secondaryActions = @(Get-SDKSecondaryActions $record) }
        if ($record.parentIndex -ge 0) { $wire.parentId = $record.parentIndex.ToString() }
        if ($null -ne $record.frame) { $wire.bounds = $record.frame }
        $elements += $wire
        $references[$id] = $record
    }
    $capture = if ($options.includeScreenshot -eq $false) { @{ status = 'unavailable'; reason = @{ code = 'CAPTURE_NOT_REQUESTED'; message = 'Screenshot was not requested' } } } else { Get-SDKCapture $process }
    $tree = if ($options.includeAX -eq $false) {
        @{ status = 'unavailable'; reason = @{ code = 'OBSERVATION_NOT_REQUESTED'; message = 'Accessibility tree was not requested' } }
    } else {
        @{ status = 'available'; elements = $elements; truncated = @($rendered.truncated) }
    }
    return @{ window = (Get-SDKWindowInfo $selected $options.appSessionId); tree = $tree; screenshot = $capture; target = $selected; bounds = $bounds; references = $references; windowCount = $candidates.Count }
}
function Invoke-SDKAction($operation) {
    $process = Resolve-SDKTarget $operation.target
    $hwnd = [long]$script:TargetHwnd
    $script:sdkCode = 'TARGET_UNAVAILABLE'
    Assert-InputAllowed $process
    $inputWindow = Get-InputWindowHandle ([IntPtr]$hwnd)
    if ($inputWindow -ne [IntPtr]$hwnd) {
        Assert-InputAllowed ([pscustomobject]@{ Id = [OCUWin32]::OwnerProcessOf($inputWindow); ProcessName = $process.ProcessName })
        Assert-WindowResponds $inputWindow $process.ProcessName
    }
    $bounds = Get-WindowBounds $process (Get-MainElement $process $hwnd) $hwnd
    $script:sdkCode = 'STALE_SNAPSHOT'
    foreach ($key in @('x', 'y', 'width', 'height')) {
        if ($null -eq $bounds -or $bounds.$key -ne $operation.bounds.$key) { throw 'Window bounds changed since observation' }
    }
    $element = $null
    $reference = $operation.element
    if ($null -ne $reference) {
        $element = Find-Element $process $reference
        if ($null -eq $element -or $reference.runtimeId.Count -eq 0 -or
            -not (Same-RuntimeId @($element.GetRuntimeId()) @($reference.runtimeId)) -or
            $element.Current.Name -cne $reference.identityName -or $element.Current.ControlType.ProgrammaticName -ne $reference.controlType) { throw 'Element changed since observation' }
        $current = Get-ElementRecord $element $reference.index $bounds $null
        foreach ($key in @('x', 'y', 'width', 'height')) {
            if ($current.frame.$key -ne $reference.frame.$key) { throw 'Element moved since observation' }
        }
        if ($operation.action.type -notin @(Get-SDKActions $current)) {
            if ($operation.action.type -notin @(Get-SDKActions $reference)) {
                $script:sdkCode = 'UNSUPPORTED_CAPABILITY'
                throw "Element does not support $($operation.action.type)"
            }
            $script:sdkCode = 'STALE_SNAPSHOT'
            throw 'Element action changed since observation'
        }
        if (-not $element.Current.IsEnabled) { $script:sdkCode = 'TARGET_UNAVAILABLE'; throw 'Element is not enabled' }
    }
    $action = $operation.action
    $script:sdkCode = 'INVALID_ARGUMENT'
    # Text fields of hosted apps expose no native edit handle; UIA ValuePattern is the only channel that
    # reaches them. It stays behind OPEN_COMPUTER_USE_WINDOWS_ALLOW_UIA_TEXT_FALLBACK because it can activate the app.
    $engine = @{ windowBounds = $bounds; windowHandle = $hwnd; element = $reference; allowFocusFallback = $true }
    switch ($action.type) {
        'click' {
            $engine.tool = 'click'; $engine.click_method = 'auto'; $engine.click_count = $action.count; $engine.mouse_button = $action.button
            $engine.x = $action.x; $engine.y = $action.y
            if ($null -eq $reference -and ($action.x -ge $bounds.width -or $action.y -ge $bounds.height)) { throw 'Click is outside the observed window' }
        }
        'scroll' { $engine.tool = 'scroll'; $engine.direction = $action.direction; $engine.pages = $action.pages }
        'drag' {
            $engine.tool = 'drag'; $engine.from_x = $action.from.x; $engine.from_y = $action.from.y; $engine.to_x = $action.to.x; $engine.to_y = $action.to.y
            foreach ($point in @($action.from, $action.to)) {
                if ($point.x -ge $bounds.width -or $point.y -ge $bounds.height) { throw 'Drag is outside the observed window' }
            }
        }
        'typeText' { $engine.tool = 'type_text'; $engine.text = $action.text }
        'pressKey' { $engine.tool = 'press_key'; $engine.key = $action.key; Test-KeySupported $action.key }
        'setValue' {
            $pattern = Get-CurrentPatternOrNull $element ([Windows.Automation.ValuePattern]::Pattern)
            if ($null -eq $pattern -or $pattern.Current.IsReadOnly) { $script:sdkCode = 'UNSUPPORTED_CAPABILITY'; throw 'Element value is not writable' }
            $engine.tool = 'set_value'; $engine.value = $action.value
        }
        'performSecondaryAction' {
            if ($action.actionId -notin @((Get-SDKSecondaryActions $current) | ForEach-Object { $_.id })) { $script:sdkCode = 'STALE_SNAPSHOT'; throw 'Secondary action changed since observation' }
            $engine.tool = 'perform_secondary_action'; $engine.action = $action.actionId
        }
        default { throw 'Unknown SDK action' }
    }
    $cancel = $null
    if (-not [string]::IsNullOrEmpty($operation.cancelEvent)) { $cancel = [System.Threading.EventWaitHandle]::OpenExisting($operation.cancelEvent) }
    try {
        if ($null -ne $cancel -and $cancel.WaitOne(0)) { $script:sdkCode = 'CANCELLED'; throw 'Action cancelled before dispatch' }
        if ($null -ne $cancel) { $script:OperationCancelled = { $cancel.WaitOne(0) }.GetNewClosure() }
        $script:sdkCode = 'TARGET_UNAVAILABLE'
        if ($operation.quietMs -gt 0) {
            $age = [OCUWin32]::InputAge()
            if ($age -lt 0) { $script:sdkCode = 'INPUT_ACTIVITY_UNKNOWN'; throw 'Desktop input age is unavailable' }
            if ($age -lt $operation.quietMs) { $script:sdkCode = 'USER_ACTIVE'; throw 'Recent desktop input prevented dispatch' }
        }
        $script:sdkEffect = 'possible'
        $script:SDKDelivery = 'appPost'
        Invoke-Operation $process $engine $element
        return $script:SDKDelivery
    } finally { $script:OperationCancelled = $null; if ($null -ne $cancel) { $cancel.Dispose() } }
}
try {
    # The owner attaches this worker to its private Job Object before releasing stdin.
    $line = [Console]::ReadLine()
    if ([string]::IsNullOrEmpty($line)) { throw 'Empty command payload' }
    $operation = $line | ConvertFrom-Json
    if ($null -eq $operation -or $operation -isnot [pscustomobject]) { throw 'Expected a command object' }
    $script:sdkCode = 'TARGET_UNAVAILABLE'
    . "$PSScriptRoot/runtime.ps1" -DefinitionsOnly
    . "$PSScriptRoot/sdk_apps.ps1"
    switch ($operation.method) {
        'appIcon' { $result = Get-SDKAppIcon $operation.identity }
        'resolveIdentity' { $result = Resolve-SDKAppIdentity $operation.query -AllowShellItems:([bool]$operation.allowShellItems) }
        'apps' { $result = @(Get-SDKRunningTargets) }
        'windows' {
            $result = @(Get-SDKAppWindows $operation.target |
                ForEach-Object { Get-SDKWindowInfo $_ $operation.appSessionId })
        }
        'validatePageTarget' {
            $null = Resolve-SDKTarget $operation.target
            $windows = @(Get-SDKAppWindows $operation.target)
            $result = ($windows.Count -eq 1 -and $windows[0].hwnd -eq $operation.target.hwnd)
        }
        'observe' { $result = Observe-SDK $operation.target $operation.options }
        'act' { $result = Invoke-SDKAction $operation }
        default { $script:sdkCode = 'INVALID_ARGUMENT'; throw 'Unknown SDK bridge method' }
    }
    $response = @{ ok = $true; result = $result }
} catch { $response = @{ ok = $false; code = $script:sdkCode; message = $_.Exception.Message; effect = $script:sdkEffect } }
$response | ConvertTo-Json -Depth 50 -Compress
