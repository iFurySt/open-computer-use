param([Parameter(Mandatory = $true)][string]$NativePath)
# A standard Open dialog shown by another process and owned by the app's window, as in Chromium browsers, through
# native MCP: observing the app reaches the dialog, its File name box takes a value, and Open returns that file.
# The dialog is also reachable by its window_id passed as the app.
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows-fixture-state.ps1")
if ($env:OS -ne "Windows_NT") { throw "Windows desktop required" }
$NativePath = (Resolve-Path -LiteralPath $NativePath).Path
$directory = Join-Path ([System.IO.Path]::GetTempPath()) ("ocu-dialog-" + [Guid]::NewGuid())
[void](New-Item -ItemType Directory -Path $directory)
$stateFile = Join-Path $directory "state.json"
# The dialog lists its own folder: the state and command files written next to state.json would change its list.
$uploadDirectory = Join-Path $directory "upload"
[void](New-Item -ItemType Directory -Path $uploadDirectory)
$upload = Join-Path $uploadDirectory "upload.png"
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
function Index-Of($result, $pattern) {
    $found = [regex]::Matches((Text $result), "(?m)^\s*(\d+) $pattern")
    Assert ($found.Count -ge 1) "No element matches '$pattern':`n$(Text $result)"
    $found[0].Groups[1].Value
}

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
    [System.IO.File]::WriteAllText(($stateFile + ".command"), (@{ sequence = $script:sequence; kind = "open"; directory = $uploadDirectory } | ConvertTo-Json -Compress), [System.Text.Encoding]::UTF8)
    Wait-For { -not (Read-State).ownerEnabled } "the Open dialog disables its owner"
    Start-Sleep -Milliseconds 1500

    # The owner is disabled behind a dialog of another process: observing the app reaches the dialog.
    $observed = Call-Tool "get_app_state" @{ include_screenshot = $false }
    Assert (-not $observed.isError -and (Text $observed) -match 'Window: "Open"') "The app was not observed through its dialog:`n$(Text $observed)"
    $listed = Text (Call-Tool "list_windows" @{})
    $dialog = @(($listed | ConvertFrom-Json).windows | Where-Object { $_.title -eq "Open" -and $_.class -eq "#32770" })
    Assert ($dialog.Count -eq 1) "list_windows did not list the dialog:`n$listed"
    $dialogId = [string]$dialog[0].window_id
    $byId = Call-Tool "get_app_state" @{ app = $dialogId; include_screenshot = $false }
    Assert (-not $byId.isError -and (Text $byId) -match 'Window: "Open"') "The dialog's window_id was not accepted as the app:`n$(Text $byId)"
    Write-Output "Cross-process dialog: observed through its owner and by its window_id."

    $fileName = Index-Of $observed "edit File name:"
    $set = Call-Tool "set_value" @{ app = $dialogId; element_index = $fileName; value = $upload }
    Assert (-not $set.isError) "The File name box did not take the path:`n$(Text $set)"
    # The split Open button has no UI Automation pattern; the click falls back to BM_CLICK.
    $open = Index-Of $set "(?:split button|button|pane) Open(?=\s|$)"
    $clicked = Call-Tool "click" @{ app = $dialogId; element_index = $open }
    Assert ((Text $clicked) -match "BM_CLICK|was delivered") "Open was not pressed:`n$(Text $clicked)"
    Wait-For { (Read-Dialog).result -eq "OK" } "the dialog returns OK"
    Assert ((Read-Dialog).fileName -eq $upload) "The dialog returned $((Read-Dialog).fileName) instead of $upload"
    Wait-For { (Read-State).ownerEnabled } "the owner is enabled again"
    Write-Output "File name set and Open pressed: the dialog returned the file."
    Write-Output "PASS"
} finally {
    if ($null -ne $native -and -not $native.HasExited) { $native.StandardInput.Close(); if (-not $native.WaitForExit(5000)) { $native.Kill() } }
    Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object { $_.CommandLine -match [regex]::Escape($stateFile) } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
