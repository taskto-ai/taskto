param([string]$Do, [string]$Name = '', [string]$Which = 'first')
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Windows.Forms, System.Drawing
Add-Type @'
using System; using System.Runtime.InteropServices;
public static class Win { [DllImport("user32.dll")] public static extern bool SetProcessDPIAware(); [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr w); [DllImport("user32.dll")] public static extern void mouse_event(int f, int x, int y, int d, IntPtr e); }
'@
[Win]::SetProcessDPIAware() | Out-Null
$A = [Windows.Automation.AutomationElement]; $S = [Windows.Automation.TreeScope]; $all = [Windows.Automation.Condition]::TrueCondition
function Tops { $ids = @(Get-Process taskto-desktop -ErrorAction SilentlyContinue).Id; @($A::RootElement.FindAll($S::Children, $all)) | Where-Object { $ids -contains $_.Current.ProcessId } }
function Under($e) { @($e.FindAll($S::Descendants, $all)) }
function Said($e) { $e.Current.ControlType.ProgrammaticName.Replace('ControlType.', '') + ' | ' + $e.Current.Name }
function Press($e) {
  $p = $null
  if ($e.TryGetCurrentPattern([Windows.Automation.InvokePattern]::Pattern, [ref]$p)) { $p.Invoke(); return "clicked $(Said $e)" }
  $r = $e.Current.BoundingRectangle; [Windows.Forms.Cursor]::Position = New-Object Drawing.Point ([int]($r.X + $r.Width / 2)), ([int]($r.Y + $r.Height / 2))
  [Win]::mouse_event(2, 0, 0, 0, 0); [Win]::mouse_event(4, 0, 0, 0, 0); "clicked by mouse $(Said $e)"
}
function Dialogs { $out = @(); foreach ($t in Tops) { if ($t.Current.ClassName -eq '#32770') { $out += $t }; $out += Under $t | Where-Object { $_.Current.ClassName -eq '#32770' } }; $out }
function TrayIcon {
  foreach ($bar in @($A::RootElement.FindAll($S::Children, $all)) | Where-Object { $_.Current.ClassName -in 'Shell_TrayWnd', 'TopLevelWindowForOverflowXamlIsland', 'NotifyIconOverflowWindow' }) {
    $hit = Under $bar | Where-Object { $_.Current.Name -like 'taskto*' -and $_.Current.ControlType -eq [Windows.Automation.ControlType]::Button } | Select-Object -First 1
    if ($hit) { return $hit }
  }
}
function OpenOverflow {
  foreach ($bar in @($A::RootElement.FindAll($S::Children, $all)) | Where-Object { $_.Current.ClassName -eq 'Shell_TrayWnd' }) {
    $c = Under $bar | Where-Object { $_.Current.Name -match 'hidden icons' } | Select-Object -First 1
    if ($c) { Press $c | Out-Null; Start-Sleep 1 }
  }
}
function Shot($file) { $b = [Windows.Forms.SystemInformation]::VirtualScreen; $i = New-Object Drawing.Bitmap $b.Width, $b.Height; $g = [Drawing.Graphics]::FromImage($i); $g.CopyFromScreen($b.Location, [Drawing.Point]::Empty, $b.Size); $i.Save($file); "$($b.Width)x$($b.Height)" }
switch ($Do) {
  shot { Shot $Name }
  dump { foreach ($t in Tops) { Said $t; Under $t | Where-Object { $_.Current.Name } | ForEach-Object { Said $_ } } }
  click {
    $from = if ($Which -eq 'dialog') { Dialogs } else { Tops }
    $hits = @($from | ForEach-Object { Under $_ } | Where-Object { $_.Current.Name.Replace('&', '') -eq $Name -and $_.Current.ControlType.ProgrammaticName -match 'Button|Hyperlink|TabItem|MenuItem' })
    if (-not $hits) { "not found $Name in $(@($from).Count) windows"; break }
    if ($Which -eq 'first') { Press $hits[0] } else { Press $hits[-1] }
  }
  focused { Said $A::FocusedElement }
  type {
    foreach ($t in Tops) { $f = Under $t | Where-Object { $_.Current.Name -eq $Name -and $_.Current.ControlType.ProgrammaticName -match 'Edit' } | Select-Object -First 1
      if ($f) { $f.SetFocus(); Start-Sleep -Milliseconds 300; [Windows.Forms.SendKeys]::SendWait($Which); "typed in $(Said $f)" } }
  }
  close { foreach ($t in Tops) { if ($t.Current.Name -eq $Name) { $t.GetCurrentPattern([Windows.Automation.WindowPattern]::Pattern).Close(); "closed $Name" } } }
  tray { $i = TrayIcon; if (-not $i) { OpenOverflow; $i = TrayIcon }; if ($i) { "tray icon: $(Said $i)" } else { "no tray icon; top windows: " + (@($A::RootElement.FindAll($S::Children, $all)) | ForEach-Object { $_.Current.ClassName }) } }
  traymenu {
    $i = TrayIcon; if (-not $i) { OpenOverflow; $i = TrayIcon }; if (-not $i) { 'no tray icon'; break }
    $r = $i.Current.BoundingRectangle; [Windows.Forms.Cursor]::Position = New-Object Drawing.Point ([int]($r.X + $r.Width / 2)), ([int]($r.Y + $r.Height / 2)); [Win]::mouse_event(8, 0, 0, 0, 0); [Win]::mouse_event(16, 0, 0, 0, 0); Start-Sleep 1
    Shot "$env:ACC_SHOTS\menu-$Name.png"
    $m = @($A::RootElement.FindAll($S::Children, $all)) | Where-Object { $_.Current.ClassName -eq '#32768' } | Select-Object -First 1
    if (-not $m) { 'no menu opened'; break }
    $items = Under $m; $items | ForEach-Object { "  $(Said $_) enabled=$($_.Current.IsEnabled)" }
    $h = $items | Where-Object { $_.Current.Name.Replace('&', '') -like "$Name*" } | Select-Object -First 1; if ($h) { Press $h } else { "no item $Name" }
  }
}
