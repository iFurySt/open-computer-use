param([Parameter(Mandatory=$true)][string]$StatePath, [long]$OwnerHandle = 0, [string]$Directory = "")
# An owner window whose Open dialog belongs to another process, as in Chromium browsers. Without -OwnerHandle it
# shows the owner window and, on the command {sequence, kind:"open"} in <StatePath>.command, starts a second copy
# of itself that shows a standard Open dialog owned by that window. The owner records whether it is enabled; the
# dialog process records its result in <StatePath>.dialog.json.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$encoding = New-Object Text.UTF8Encoding($false)
function Write-State($path, $state) {
    $temp = $path + '.tmp'; [IO.File]::WriteAllText($temp, ($state | ConvertTo-Json -Compress), $encoding)
    if (Test-Path $path) { [IO.File]::Replace($temp, $path, ($path + '.bak')); [IO.File]::Delete($path + '.bak') } else { [IO.File]::Move($temp, $path) }
}

if ($OwnerHandle -ne 0) {
    Add-Type -ReferencedAssemblies System.Windows.Forms -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
using System.Text;

public class ForeignOwner : System.Windows.Forms.IWin32Window {
    public ForeignOwner(IntPtr handle) { Handle = handle; }
    public IntPtr Handle { get; private set; }

    [DllImport("user32.dll")]
    private static extern IntPtr GetFocus();
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassName(IntPtr hwnd, StringBuilder name, int length);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetWindowText(IntPtr hwnd, StringBuilder text, int length);

    public static string ReadFocusedEdit() {
        IntPtr hwnd = GetFocus();
        var type = new StringBuilder(256);
        GetClassName(hwnd, type, type.Capacity);
        if (type.ToString() != "Edit") return null;
        var text = new StringBuilder(1024);
        GetWindowText(hwnd, text, text.Capacity);
        return text.ToString();
    }
}
"@
    $dialog = New-Object Windows.Forms.OpenFileDialog
    $dialog.Title = 'Open'
    $dialog.InitialDirectory = $Directory
    $dialog.Filter = 'PNG images (*.png)|*.png|All files (*.*)|*.*'
    $script:lastEditText = $null
    $editProbe = New-Object Windows.Forms.Timer
    $editProbe.Interval = 100
    $editProbe.Add_Tick({
        $text = [ForeignOwner]::ReadFocusedEdit()
        if ($null -ne $text -and $text -cne $script:lastEditText) {
            Write-State ($StatePath + '.edit.json') @{ text = $text }
            $script:lastEditText = $text
        }
    })
    $editProbe.Start()
    try { $result = $dialog.ShowDialog((New-Object ForeignOwner ([IntPtr]$OwnerHandle))) }
    finally { $editProbe.Dispose() }
    Write-State ($StatePath + '.dialog.json') ([ordered]@{ result = [string]$result; fileName = $dialog.FileName })
    return
}

Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern bool IsWindowEnabled(IntPtr h);' -Name OwnerProbe -Namespace OCU
$form = New-Object Windows.Forms.Form
$form.Text = 'OCU Dialog Owner'
$form.StartPosition = 'Manual'; $form.Location = New-Object Drawing.Point(160, 160); $form.Size = New-Object Drawing.Size(420, 220)
$label = New-Object Windows.Forms.Label; $label.Text = 'Waiting for a file'; $label.AutoSize = $true; $label.Location = New-Object Drawing.Point(20, 20)
$form.Controls.Add($label)
$state = [ordered]@{ sequence = 0; ownerEnabled = $true; handle = 0 }
$timer = New-Object Windows.Forms.Timer; $timer.Interval = 150
$timer.Add_Tick({
    if (Test-Path ($StatePath + '.command')) {
        try {
            $command = [IO.File]::ReadAllText($StatePath + '.command') | ConvertFrom-Json
            if ($command.sequence -gt $state.sequence) {
                $state.sequence = $command.sequence
                if ($command.kind -eq 'open') {
                    Start-Process powershell.exe -ArgumentList @('-NoProfile', '-STA', '-File', "`"$PSCommandPath`"", '-StatePath', "`"$StatePath`"", '-OwnerHandle', $form.Handle.ToInt64(), '-Directory', "`"$($command.directory)`"")
                }
            }
        } catch { }
    }
    $state.ownerEnabled = [OCU.OwnerProbe]::IsWindowEnabled($form.Handle)
    $state.handle = $form.Handle.ToInt64()
    Write-State $StatePath $state
})
$form.Add_Shown({ $timer.Start() })
[void]$form.ShowDialog()
