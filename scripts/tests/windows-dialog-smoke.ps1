param([Parameter(Mandatory = $true)][string]$NativePath, [switch]$ExpectOriginal)
# A standard Open dialog shown by another process and owned by the app's window, as in Chromium browsers, through
# native MCP: observing the app reaches the dialog, its File name box takes a value, and Open returns that file.
# An explicit window_id must still belong to the owner app or its verified modal dialog.
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows-fixture-state.ps1")
if ($env:OS -ne "Windows_NT") { throw "Windows desktop required" }
$NativePath = (Resolve-Path -LiteralPath $NativePath).Path
$directory = Join-Path ([System.IO.Path]::GetTempPath()) ("ocu-dialog-" + [Guid]::NewGuid())
[void](New-Item -ItemType Directory -Path $directory)
$stateFile = Join-Path $directory "state.json"
$upload = Join-Path $directory "upload.png"
$fixture = $null
$native = $null
$requestId = 0
$sequence = 0

function Assert($condition, $message) { if (-not $condition) { throw $message } }
function Wait-For($test, $description) {
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    do {
        try { if (& $test) { return } } catch { }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Timeout: $description"
}
function Read-State { Read-WindowsFixtureState $stateFile }
function Read-Dialog { Read-WindowsFixtureState ($stateFile + ".dialog.json") }
function Send-Request($method, $parameters) {
    $script:requestId += 1
    $message = @{ jsonrpc = "2.0"; id = $script:requestId; method = $method; params = $parameters }
    $bytes = [Text.Encoding]::UTF8.GetBytes(($message | ConvertTo-Json -Depth 20 -Compress) + "`n")
    $native.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
    $native.StandardInput.BaseStream.Flush()
    $read = $native.StandardOutput.ReadLineAsync()
    Assert ($read.Wait(60000)) "MCP timed out"
    Assert (-not [string]::IsNullOrWhiteSpace($read.Result)) "MCP exited"
    $response = $read.Result | ConvertFrom-Json
    Assert ($response.id -eq $script:requestId -and $null -eq $response.error) "Unexpected RPC response"
    return $response.result
}
function Call-Tool($tool, $arguments) {
    if (-not $arguments.ContainsKey("app")) { $arguments.app = "OCU Dialog Owner" }
    Send-Request "tools/call" @{ name = $tool; arguments = $arguments }
}
function Text($result) { ($result.content | Where-Object type -eq "text" | ForEach-Object text) -join "`n" }

try {
    Add-Type -AssemblyName System.Drawing
    $bitmap = New-Object System.Drawing.Bitmap 8, 8
    $bitmap.Save($upload, [System.Drawing.Imaging.ImageFormat]::Png); $bitmap.Dispose()
    $fixtureSource = Join-Path $PSScriptRoot "fixtures/WindowsDialogFixture.ps1"
    $fixture = Start-Process powershell.exe -ArgumentList @("-NoProfile", "-STA", "-File", "`"$fixtureSource`"", "-StatePath", "`"$stateFile`"") -PassThru
    Wait-For { (Read-State).handle -ne 0 } "owner window startup"
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = $NativePath
    $start.Arguments = "mcp"
    $start.UseShellExecute = $false
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = [System.Text.Encoding]::UTF8
    $native = New-Object System.Diagnostics.Process
    $native.StartInfo = $start
    [void]$native.Start()
    $null = Send-Request "initialize" @{ protocolVersion = "2025-03-26"; capabilities = @{}; clientInfo = @{ name = "windows-dialog-smoke"; version = "1" } }

    $script:sequence += 1
    [System.IO.File]::WriteAllText(($stateFile + ".command"), (@{ sequence = $script:sequence; kind = "open"; directory = $directory } | ConvertTo-Json -Compress), [System.Text.Encoding]::UTF8)
    Wait-For { -not (Read-State).ownerEnabled } "the Open dialog disables its owner"
    Start-Sleep -Milliseconds 1500

    # The owner is disabled behind a dialog of another process: observing the app reaches the dialog.
    $observed = Call-Tool "get_app_state" @{ include_screenshot = $false }
    if ($ExpectOriginal) {
        Assert (-not $observed.isError -and (Text $observed) -match 'Window: "OCU Dialog Owner"') "Baseline did not observe the blocked owner"
        Write-Output "PASS: baseline observes the blocked owner while the cross-process dialog is open."
        return
    }
    Assert (-not $observed.isError -and (Text $observed) -match 'Window: "Open"') "The app was not observed through its dialog:`n$(Text $observed)"
    $listed = (Text (Call-Tool "list_windows" @{})) | ConvertFrom-Json
    $dialog = $listed.windows | Where-Object { $_.title -eq "Open" -and $_.class -eq "#32770" } | Select-Object -First 1
    Assert ($null -ne $dialog -and $dialog.owner_window_id -eq (Read-State).handle) "list_windows did not report the verified owned dialog"
    $byId = Call-Tool "get_app_state" @{ window_id = [long]$dialog.window_id; include_screenshot = $false }
    Assert (-not $byId.isError -and (Text $byId) -match 'Window: "Open"') "The dialog's window_id was not accepted:`n$(Text $byId)"

    # The shell's Win32 field may appear as a generic pane in UI Automation.
    # A fresh Open dialog focuses its File name edit, so use the normal focused typing path.
    $typed = Call-Tool "type_text" @{ text = $upload }
    Assert (-not $typed.isError) "The File name box did not take the path:`n$(Text $typed)"
    Wait-For { (Read-WindowsFixtureState ($stateFile + ".edit.json")).text -ceq $upload } "the file name edit contains the requested path"
    Write-Output "The native edit contains the requested path."
    # The shell can expose its Open button as a pane with no stable UI Automation identity.
    # Use the current observed frame to click the button inside the verified dialog.
    $visible = Call-Tool "get_app_state" @{ window_id = [long]$dialog.window_id }
    Assert (-not $visible.isError -and ($visible.content | Where-Object type -eq "image")) "The file dialog screenshot was unavailable"
    $open = [regex]::Matches((Text $visible), '(?m)^\s*\d+ (?:split button|button|pane) Open\s.*?Frame: \{x: (-?\d+), y: (-?\d+), width: (\d+), height: (\d+)\}')
    Assert ($open.Count -eq 1) "Expected one visible Open button:`n$(Text $visible)"
    $frame = $open[0].Groups
    $x = [int]$frame[1].Value + [int]$frame[3].Value / 2
    $y = [int]$frame[2].Value + [int]$frame[4].Value / 2
    $clicked = Call-Tool "click" @{ x = $x; y = $y; click_method = "app_post" }
    Assert (-not $clicked.isError) "Open was not pressed:`n$(Text $clicked)"
    try { Wait-For { (Read-Dialog).result -eq "OK" } "the dialog returns OK" }
    catch {
        Write-Output (Text (Call-Tool "get_app_state" @{ include_screenshot = $false }))
        throw
    }
    Assert ((Read-Dialog).fileName -eq $upload) "The dialog returned $((Read-Dialog).fileName) instead of $upload"
    Wait-For { (Read-State).ownerEnabled } "the owner is enabled again"
    Write-Output "Path typed and Open pressed: the dialog returned the file."
    Write-Output "PASS"
} finally {
    if ($null -ne $native -and -not $native.HasExited) { $native.StandardInput.Close(); if (-not $native.WaitForExit(5000)) { $native.Kill() } }
    Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object { $_.CommandLine -match [regex]::Escape($stateFile) } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
