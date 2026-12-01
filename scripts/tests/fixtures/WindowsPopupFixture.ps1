param([Parameter(Mandatory=$true)][string]$StatePath)
# A WPF window that opens popups on command: a ContextMenu and a ComboBox dropdown, each a separate popup HWND,
# plus a second top-level window. It records which menu item ran and which combo item is selected.
# Commands arrive as JSON {sequence, kind} in <StatePath>.command.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName PresentationFramework, PresentationCore, WindowsBase
[xml]$xaml = @'
<Window xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation" Title="OCU Popup Fixture" Width="520" Height="360" Left="120" Top="120" WindowStartupLocation="Manual">
  <StackPanel Margin="16">
    <Button Name="Anchor" Content="Menu anchor" Width="160" Height="36" HorizontalAlignment="Left">
      <Button.ContextMenu>
        <ContextMenu Name="Menu">
          <MenuItem Header="Popup Open"/>
          <MenuItem Header="Popup Rename"/>
          <MenuItem Header="Popup Delete"/>
        </ContextMenu>
      </Button.ContextMenu>
    </Button>
    <ComboBox Name="Combo" Width="200" Margin="0,16,0,0" HorizontalAlignment="Left" SelectedIndex="0">
      <ComboBoxItem Content="Alpha"/>
      <ComboBoxItem Content="Bravo"/>
      <ComboBoxItem Content="Charlie"/>
    </ComboBox>
  </StackPanel>
</Window>
'@
$window = [Windows.Markup.XamlReader]::Load((New-Object System.Xml.XmlNodeReader $xaml))
$anchor = $window.FindName('Anchor'); $menu = $window.FindName('Menu'); $combo = $window.FindName('Combo')
$state = [ordered]@{ sequence = 0; clicked = ''; menu = $false; combo = $false; second = $false; selected = 'Alpha' }
foreach ($item in $menu.Items) { $item.Add_Click({ param($sender, $e) $state.clicked = [string]$sender.Header }) }
$second = $null
$encoding = New-Object Text.UTF8Encoding($false)
$last = ''
$timer = New-Object Windows.Threading.DispatcherTimer
$timer.Interval = [TimeSpan]::FromMilliseconds(150)
$timer.Add_Tick({
    if (Test-Path ($StatePath + '.command')) {
        try {
            $command = [IO.File]::ReadAllText($StatePath + '.command') | ConvertFrom-Json
            if ($command.sequence -gt $state.sequence) {
                $state.sequence = $command.sequence
                switch ($command.kind) {
                    'menu' { $menu.PlacementTarget = $anchor; $menu.Placement = 'Bottom'; $menu.IsOpen = $true }
                    'combo' { $combo.IsDropDownOpen = $true }
                    'close' { $menu.IsOpen = $false; $combo.IsDropDownOpen = $false }
                    'second' {
                        $script:second = New-Object Windows.Window
                        $script:second.Title = 'OCU Popup Second'; $script:second.Width = 300; $script:second.Height = 200
                        $script:second.Left = 700; $script:second.Top = 140; $script:second.WindowStartupLocation = 'Manual'
                        $button = New-Object Windows.Controls.Button; $button.Content = 'Second button'
                        $button.Add_Click({ $state.clicked = 'Second button' })
                        $script:second.Content = $button
                        $script:second.Show()
                    }
                }
            }
        } catch { }
    }
    $state.menu = $menu.IsOpen; $state.combo = $combo.IsDropDownOpen
    $state.second = ($null -ne $script:second -and $script:second.IsVisible)
    $state.selected = [string]$combo.SelectedItem.Content
    $json = $state | ConvertTo-Json -Compress
    if ($json -eq $script:last) { return }
    $script:last = $json
    $temp = $StatePath + '.tmp'; [IO.File]::WriteAllText($temp, $json, $encoding)
    if (Test-Path $StatePath) { [IO.File]::Replace($temp, $StatePath, ($StatePath + '.bak')); [IO.File]::Delete($StatePath + '.bak') } else { [IO.File]::Move($temp, $StatePath) }
})
$window.Add_ContentRendered({ $timer.Start() })
[void]$window.ShowDialog()
