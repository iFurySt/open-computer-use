param([Parameter(Mandatory=$true)][string]$StatePath)
# A WPF window with one TextBox and no child HWNDs, so text selection and editing chords go through UI Automation's
# text pattern. It records the text and the current selection.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName PresentationFramework, PresentationCore, WindowsBase
[xml]$xaml = @'
<Window xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation" Title="OCU Text Fixture" Width="460" Height="200" Left="140" Top="140" WindowStartupLocation="Manual">
  <StackPanel Margin="16">
    <TextBox Name="Field" AutomationProperties.Name="Text field" Width="380" Height="32" HorizontalAlignment="Left" Text="alpha beta gamma"/>
  </StackPanel>
</Window>
'@
$window = [Windows.Markup.XamlReader]::Load((New-Object System.Xml.XmlNodeReader $xaml))
$field = $window.FindName('Field')
$encoding = New-Object Text.UTF8Encoding($false)
$last = ''
$timer = New-Object Windows.Threading.DispatcherTimer
$timer.Interval = [TimeSpan]::FromMilliseconds(100)
$timer.Add_Tick({
    $json = [ordered]@{ text = $field.Text; selectionStart = $field.SelectionStart; selectionLength = $field.SelectionLength } | ConvertTo-Json -Compress
    if ($json -eq $script:last) { return }
    $script:last = $json
    $temp = $StatePath + '.tmp'; [IO.File]::WriteAllText($temp, $json, $encoding)
    if (Test-Path $StatePath) { [IO.File]::Replace($temp, $StatePath, ($StatePath + '.bak')); [IO.File]::Delete($StatePath + '.bak') } else { [IO.File]::Move($temp, $StatePath) }
})
$window.Add_ContentRendered({ $timer.Start() })
[void]$window.ShowDialog()
