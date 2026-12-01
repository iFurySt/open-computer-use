param([Parameter(Mandatory = $true)][string]$NativePath)
# Real WPF text through native MCP: select_text and the ctrl+a/ctrl+c chords on a TextBox that has no child HWND, so
# both go through UI Automation's text pattern. The clipboard is restored afterwards.
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows-fixture-state.ps1")
if ($env:OS -ne "Windows_NT") { throw "Windows desktop required" }
$NativePath = (Resolve-Path -LiteralPath $NativePath).Path
$directory = Join-Path ([System.IO.Path]::GetTempPath()) ("ocu-text-" + [Guid]::NewGuid())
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
    if (-not $arguments.ContainsKey("app")) { $arguments.app = "OCU Text Fixture" }
    Send-Request "tools/call" @{ name = $tool; arguments = $arguments }
}
function Text($result) { ($result.content | Where-Object type -eq "text" | ForEach-Object text) -join "`n" }
function Index-Of($result, $pattern) {
    $found = [regex]::Matches((Text $result), "(?m)^\s*(\d+) $pattern")
    Assert ($found.Count -ge 1) "No element matches '$pattern':`n$(Text $result)"
    $found[0].Groups[1].Value
}
Add-Type 'using System; using System.Runtime.InteropServices; public static class TextSmokeWindow { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); }'
function Selection { $state = Read-State; "$($state.selectionStart),$($state.selectionLength)" }

$savedClipboard = $null
try { $savedClipboard = Get-Clipboard -Format Text -Raw } catch { }
try {
    $fixtureSource = Join-Path $PSScriptRoot "fixtures/WindowsTextFixture.ps1"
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
    $null = Send-Request "initialize" @{ protocolVersion = "2025-03-26"; capabilities = @{}; clientInfo = @{ name = "windows-text-smoke"; version = "1" } }

    $observed = Call-Tool "get_app_state" @{ include_screenshot = $false }
    Assert (-not $observed.isError) (Text $observed)
    $field = Index-Of $observed "edit Text field"
    $foreground = [TextSmokeWindow]::GetForegroundWindow()
    $selected = Call-Tool "select_text" @{ element_index = $field; text = "beta" }
    Assert (-not $selected.isError -and (Text $selected) -match "selected 4 characters") (Text $selected)
    Assert ([TextSmokeWindow]::GetForegroundWindow() -eq $foreground) "select_text changed the foreground window"
    Wait-For { (Selection) -eq "6,4" } "select_text selects beta"
    $missing = Call-Tool "select_text" @{ element_index = $field; text = "delta" }
    Assert ($missing.isError -and (Text $missing) -match "does not contain") (Text $missing)
    Assert ((Selection) -eq "6,4") "A failed select_text changed the selection"
    Write-Output "select_text: exact match selected, missing text refused without changing the selection."
    # A refused action drops the observed state, so observe again.
    $observed = Call-Tool "get_app_state" @{ include_screenshot = $false }
    Assert (-not $observed.isError) (Text $observed)

    $all = Call-Tool "press_key" @{ key = "ctrl+a" }
    Assert (-not $all.isError -and (Text $all) -match "selected all 16 characters") (Text $all)
    Wait-For { (Selection) -eq "0,16" } "ctrl+a selects all through UI Automation"
    $copied = Call-Tool "press_key" @{ key = "ctrl+c" }
    Assert (-not $copied.isError -and (Text $copied) -match "copied 16") (Text $copied)
    Assert ((Get-Clipboard -Format Text -Raw) -ceq "alpha beta gamma") "ctrl+c did not copy the selection"
    $cut = Call-Tool "press_key" @{ key = "ctrl+x" }
    Assert ($cut.isError -and (Text $cut) -match "no background equivalent") (Text $cut)
    Assert ((Read-State).text -eq "alpha beta gamma") "A refused ctrl+x changed the text"
    Write-Output "Chords through UI Automation: select all and copy ran, cut refused."
    # perform_actions: steps run in order on the starting observation, and the result reports each one.
    $observed = Call-Tool "get_app_state" @{ include_screenshot = $false }
    $field = Index-Of $observed "edit Text field"
    $batch = Call-Tool "perform_actions" @{ actions = @(
        @{ tool = "select_text"; element_index = $field; text = "gamma" },
        @{ tool = "wait"; ms = 50 },
        @{ tool = "select_text"; element_index = $field; text = "alpha" }) }
    $batchText = Text $batch
    Assert (-not $batch.isError -and $batchText -match "Step 1 select_text: select_text: selected 5" -and $batchText -match "Step 2 wait: waited 50 ms" -and $batchText -match "Step 3 select_text: done") $batchText
    Wait-For { (Selection) -eq "0,5" } "the last batch step's selection"
    $refused = Call-Tool "perform_actions" @{ actions = @(@{ tool = "select_text"; element_index = $field; text = "beta" }, @{ tool = "select_text"; element_index = $field; text = "delta" }) }
    Assert ($refused.isError -and (Text $refused) -match "Step 2 select_text failed" -and (Text $refused) -match "Steps 1-1 were delivered") (Text $refused)
    Wait-For { (Selection) -eq "6,4" } "the step before the failure was delivered"
    Write-Output "perform_actions: steps ran in order, a failing step stopped the batch and reported what was delivered."
    # A coordinate click would fall back to posted messages, which WPF ignores: refused rather than a false success.
    $shot = Call-Tool "get_app_state" @{}
    Assert (-not $shot.isError) (Text $shot)
    $posted = Call-Tool "click" @{ x = 120; y = 70 }
    Assert ($posted.isError -and (Text $posted) -match "ignores posted mouse clicks") (Text $posted)
    Write-Output "Posted click to WPF refused."
    Write-Output "PASS"
} finally {
    if ($null -ne $savedClipboard -and $savedClipboard -ne "") { Set-Clipboard -Value $savedClipboard }
    if ($null -ne $native -and -not $native.HasExited) { $native.StandardInput.Close(); if (-not $native.WaitForExit(5000)) { $native.Kill() } }
    if ($null -ne $fixture -and -not $fixture.HasExited) { $fixture.Kill() }
    Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
