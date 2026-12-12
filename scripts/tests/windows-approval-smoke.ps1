param([Parameter(Mandatory = $true)][string]$NativePath)
# Per-app approvals through native MCP: a client that shows prompts is asked on first use and its answer holds for
# the session; "always" is written to the approvals file, which is also how a client without prompts gets access.
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows-fixture-state.ps1")
if ($env:OS -ne "Windows_NT") { throw "Windows desktop required" }
$NativePath = (Resolve-Path -LiteralPath $NativePath).Path
$directory = Join-Path ([System.IO.Path]::GetTempPath()) ("ocu-approval-" + [Guid]::NewGuid())
[void](New-Item -ItemType Directory -Path $directory)
$stateFile = Join-Path $directory "state.json"
$approvalsFile = Join-Path $directory "approved-apps.txt"
$fixture = $null
$native = $null
$requestId = 0

function Assert($condition, $message) { if (-not $condition) { throw $message } }
function Wait-For($test, $description) {
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    do {
        try { if (& $test) { return } } catch { }
        Start-Sleep -Milliseconds 50
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Timeout: $description"
}
function Write-Message($message) {
    $bytes = [Text.Encoding]::UTF8.GetBytes(($message | ConvertTo-Json -Depth 20 -Compress) + "`n")
    $native.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
    $native.StandardInput.BaseStream.Flush()
}
function Read-Message {
    $read = $native.StandardOutput.ReadLineAsync()
    Assert ($read.Wait(40000)) "MCP timed out"
    Assert (-not [string]::IsNullOrWhiteSpace($read.Result)) "MCP exited"
    return $read.Result | ConvertFrom-Json
}
function Start-Native([bool]$prompts) {
    if ($null -ne $script:native -and -not $script:native.HasExited) { $script:native.StandardInput.Close(); [void]$script:native.WaitForExit(5000) }
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = $NativePath
    $start.Arguments = "mcp"
    $start.UseShellExecute = $false
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = [System.Text.Encoding]::UTF8
    [void]$start.EnvironmentVariables.Remove("OPEN_COMPUTER_USE_APP_APPROVALS")
    $start.EnvironmentVariables["OPEN_COMPUTER_USE_APPROVALS_FILE"] = $approvalsFile
    $script:native = New-Object System.Diagnostics.Process
    $script:native.StartInfo = $start
    [void]$script:native.Start()
    $capabilities = if ($prompts) { @{ elicitation = @{ form = @{} } } } else { @{} }
    $script:requestId += 1
    Write-Message @{ jsonrpc = "2.0"; id = $script:requestId; method = "initialize"; params = @{ protocolVersion = "2025-11-25"; capabilities = $capabilities; clientInfo = @{ name = "windows-approval-smoke"; version = "1" } } }
    $initialized = Read-Message
    Assert ($initialized.result.protocolVersion -eq "2025-11-25") "The server did not take protocol 2025-11-25"
}
# Calls get_app_state; when the server asks for approval, answers with $decision. Returns the prompt (or $null) and result.
function Observe($decision) {
    $script:requestId += 1
    $id = $script:requestId
    Write-Message @{ jsonrpc = "2.0"; id = $id; method = "tools/call"; params = @{ name = "get_app_state"; arguments = @{ app = "OCU Text Fixture"; include_screenshot = $false } } }
    $prompt = $null
    while ($true) {
        $message = Read-Message
        if ($message.method -eq "elicitation/create") {
            $prompt = $message
            Assert ($null -ne $decision) "The server asked for approval when it should not have: $($message.params.message)"
            Write-Message @{ jsonrpc = "2.0"; id = $message.id; result = @{ action = "accept"; content = @{ decision = $decision } } }
            continue
        }
        Assert ($message.id -eq $id) "Unexpected message: $($message | ConvertTo-Json -Compress -Depth 10)"
        return [pscustomobject]@{ prompt = $prompt; result = $message.result; text = (($message.result.content | Where-Object type -eq "text" | ForEach-Object text) -join "`n") }
    }
}

try {
    $fixtureSource = Join-Path $PSScriptRoot "fixtures/WindowsTextFixture.ps1"
    $fixture = Start-Process powershell.exe -ArgumentList @("-NoProfile", "-STA", "-File", "`"$fixtureSource`"", "-StatePath", "`"$stateFile`"") -PassThru
    Wait-For { Test-Path -LiteralPath $stateFile } "WPF startup"

    Start-Native $true
    $denied = Observe "deny"
    Assert ($null -ne $denied.prompt -and $denied.prompt.params.message -match "powershell") "No approval prompt naming the app"
    Assert ($denied.prompt.params.requestedSchema.properties.decision.enum -contains "always") "The prompt offers no always choice"
    Assert ($denied.prompt.params.requestedSchema.properties.decision.enum -contains "allow") "The prompt offers no allow value for hosts that only show Approve"
    Assert ($denied.result.isError -and $denied.text -match "denied access to powershell") $denied.text
    $again = Observe $null
    Assert ($again.result.isError -and $again.text -match "denied access") "A session denial did not hold: $($again.text)"
    Write-Output "Deny: the prompt names the app, nothing is returned, and the denial holds without asking again."

    Start-Native $true
    $always = Observe "always"
    Assert ($null -ne $always.prompt -and -not $always.result.isError -and $always.text -match "OCU Text Fixture") $always.text
    Assert ((Get-Content -LiteralPath $approvalsFile) -contains "powershell") "Always allow was not written to the approvals file"
    Write-Output "Always allow: the app is observed and kept in the approvals file."

    Start-Native $false
    $fromFile = Observe $null
    Assert (-not $fromFile.result.isError) "An app in the approvals file was refused: $($fromFile.text)"
    Remove-Item -LiteralPath $approvalsFile
    Start-Native $false
    $noPrompt = Observe $null
    Assert ($noPrompt.result.isError -and $noPrompt.text -match [regex]::Escape($approvalsFile)) "A client without prompts was not told about the approvals file: $($noPrompt.text)"
    Write-Output "Client without prompts: allowed through the approvals file, otherwise told how to approve."
    Write-Output "PASS"
} finally {
    if ($null -ne $native -and -not $native.HasExited) { $native.StandardInput.Close(); if (-not $native.WaitForExit(5000)) { $native.Kill() } }
    if ($null -ne $fixture -and -not $fixture.HasExited) { $fixture.Kill() }
    Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
}
