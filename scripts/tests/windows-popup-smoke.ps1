param([Parameter(Mandatory = $true)][string]$NativePath)
# Real WPF popups and a second window through native MCP: an open context menu is observed and its item runs by
# element index, the screenshot shows the menu, and list_windows plus get_app_state window_id reach a second window
# whose button the next click presses.
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows-fixture-state.ps1")
if ($env:OS -ne "Windows_NT") { throw "Windows desktop required" }
$NativePath = (Resolve-Path -LiteralPath $NativePath).Path
$directory = Join-Path ([System.IO.Path]::GetTempPath()) ("ocu-popup-" + [Guid]::NewGuid())
[void](New-Item -ItemType Directory -Path $directory)
$stateFile = Join-Path $directory "state.json"
$fixture = $null
$native = $null
$requestId = 0
$sequence = 0

function Assert($condition, $message) { if (-not $condition) { throw $message } }
function Wait-For($test, $description) {
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    do {
        try { if (& $test) { return } } catch { }
        Start-Sleep -Milliseconds 50
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Timeout: $description"
}
function Read-State { Read-WindowsFixtureState $stateFile }
function Send-Request($method, $parameters) {
    $script:requestId += 1
    $message = @{ jsonrpc = "2.0"; id = $script:requestId; method = $method; params = $parameters }
    $bytes = [Text.Encoding]::UTF8.GetBytes(($message | ConvertTo-Json -Depth 20 -Compress) + "`n")
    $native.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
    $native.StandardInput.BaseStream.Flush()
    $read = $native.StandardOutput.ReadLineAsync()
    Assert ($read.Wait(40000)) "MCP timed out"
    Assert (-not [string]::IsNullOrWhiteSpace($read.Result)) "MCP exited"
    $response = $read.Result | ConvertFrom-Json
    Assert ($response.id -eq $script:requestId -and $null -eq $response.error) "Unexpected RPC response"
    return $response.result
}
function Call-Tool($tool, $arguments) {
    if (-not $arguments.ContainsKey("app")) { $arguments.app = "OCU Popup Fixture" }
    Send-Request "tools/call" @{ name = $tool; arguments = $arguments }
}
function Text($result) { ($result.content | Where-Object type -eq "text" | ForEach-Object text) -join "`n" }
function Index-Of($result, $pattern) {
    $found = [regex]::Matches((Text $result), "(?m)^\s*(\d+) $pattern")
    Assert ($found.Count -ge 1) "No element matches '$pattern':`n$(Text $result)"
    $found[0].Groups[1].Value
}
function Send-FixtureCommand($kind) {
    $script:sequence += 1
    $message = @{ sequence = $script:sequence; kind = $kind } | ConvertTo-Json -Compress
    [System.IO.File]::WriteAllText(($stateFile + ".command"), $message, [System.Text.Encoding]::UTF8)
    Wait-For { (Read-State).sequence -eq $script:sequence } "fixture command $kind"
    Start-Sleep -Milliseconds 300
}

try {
    $fixtureSource = Join-Path $PSScriptRoot "fixtures/WindowsPopupFixture.ps1"
    $fixture = Start-Process powershell.exe -ArgumentList @("-NoProfile", "-STA", "-File", "`"$fixtureSource`"", "-StatePath", "`"$stateFile`"") -PassThru
    Wait-For { Test-Path -LiteralPath $stateFile } "WPF startup"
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
    $null = Send-Request "initialize" @{ protocolVersion = "2025-03-26"; capabilities = @{}; clientInfo = @{ name = "windows-popup-smoke"; version = "1" } }

    # An open context menu: its items are listed and one runs by element index.
    Send-FixtureCommand "menu"
    Assert (Read-State).menu "The context menu did not open"
    $observed = Call-Tool "get_app_state" @{}
    Assert (-not $observed.isError) (Text $observed)
    Assert (@($observed.content | Where-Object type -eq "image").Count -eq 1) "No screenshot with the menu open"
    $listed = (Text (Call-Tool "list_windows" @{})) | ConvertFrom-Json
    Assert (@($listed.windows | Where-Object kind -eq 'popup').Count -ge 1) "list_windows did not list the open menu as a popup"
    $rename = Index-Of $observed "menu item Popup Rename"
    $clicked = Call-Tool "click" @{ element_index = $rename }
    Assert (-not $clicked.isError) (Text $clicked)
    Wait-For { (Read-State).clicked -eq "Popup Rename" } "menu item click"
    Assert (-not (Read-State).menu) "The menu stayed open after its item ran"
    Write-Output "Context menu: items observed, popup listed, item ran by element index."

    # A second top-level window: listed, observed by window_id, and the next action acts on it.
    Send-FixtureCommand "second"
    Wait-For { (Read-State).second } "second window"
    $windows = (Text (Call-Tool "list_windows" @{})) | ConvertFrom-Json
    $match = $windows.windows | Where-Object title -eq 'OCU Popup Second' | Select-Object -First 1
    Assert ($null -ne $match -and $match.window_id -gt 0 -and $match.bounds.w -gt 0) "list_windows did not list the second window"
    $second = Call-Tool "get_app_state" @{ window_id = [long]$match.window_id; include_screenshot = $false }
    Assert (-not $second.isError -and (Text $second) -match 'Window: "OCU Popup Second"') (Text $second)
    $button = Index-Of $second "button Second button"
    $pressed = Call-Tool "click" @{ element_index = $button }
    Assert (-not $pressed.isError) (Text $pressed)
    Wait-For { (Read-State).clicked -eq "Second button" } "second window button"
    $wrongApp = Call-Tool "get_app_state" @{ app = "explorer"; window_id = [long]$match.window_id; include_screenshot = $false }
    Assert ($wrongApp.isError -and (Text $wrongApp) -match "belongs to|appNotFound") "A window_id of another app was accepted: $(Text $wrongApp)"
    Write-Output "Second window: listed, observed by window_id, button pressed, other-app window_id refused."
    Write-Output "PASS"
} finally {
    if ($null -ne $native -and -not $native.HasExited) { $native.StandardInput.Close(); if (-not $native.WaitForExit(5000)) { $native.Kill() } }
    if ($null -ne $fixture -and -not $fixture.HasExited) { $fixture.Kill() }
    Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
