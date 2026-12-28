# Starts the installed app as a person does, which must show the taskto window and keep This computer hidden,
# opens This computer from the window's frame, and then the taskto window with "Open taskto.ai" in the panel, in
# the tray menu and by starting the app again. Last, it presses the page's pairing link, which must bring the question. It looks at the screen: the window must be visible, its page painted, and a second press must
# bring it back in front of the panel. The app starts its window itself here, so what it hands that process
# is checked too, which "windowcheck", that starts the window's process on its own, can't see.
#
# The hosted arm64 image never finished Windows' first-run setup: its full-screen page is above every other
# window, a topmost one too, and takes the clicks. It is the runner's, so nothing here touches it. With
# -OwnDesktop the check runs on a desktop of its own, which is shown meanwhile. That one has no taskbar.
param(
  [Parameter(Mandatory)][string]$Program,
  [Parameter(Mandatory)][string]$WindowCheck,
  [switch]$OwnDesktop
)
$ErrorActionPreference = 'Stop'

if ($OwnDesktop) {
  Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;

public static class OwnDesktop {
  [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
  struct Startup {
    public int size; public string reserved, desktop, title;
    public int x, y, width, height, columns, rows, fill, flags;
    public short show, extra;
    public IntPtr extraData, input, output, error;
  }
  [StructLayout(LayoutKind.Sequential)]
  struct Started { public IntPtr process, thread; public int processId, threadId; }

  [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
  static extern IntPtr CreateDesktopW(string name, IntPtr device, IntPtr mode, uint flags, uint access, IntPtr security);
  [DllImport("user32.dll", SetLastError = true)] static extern IntPtr OpenInputDesktop(uint flags, bool inherit, uint access);
  [DllImport("user32.dll", SetLastError = true)] static extern bool SwitchDesktop(IntPtr desktop);
  [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr handle);
  [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
  static extern bool CreateProcessW(string program, StringBuilder command, IntPtr process, IntPtr thread, bool inherit,
    uint flags, IntPtr environment, string directory, ref Startup startup, out Started started);

  const uint All = 0x10000000, Switch = 0x0100, NoConsole = 0x08000000;

  static void Must(bool done, string what) {
    if (!done) throw new Win32Exception(Marshal.GetLastWin32Error(), what + ": " + new Win32Exception(Marshal.GetLastWin32Error()).Message);
  }

  public static int Run(string program, string arguments, int milliseconds) {
    var before = OpenInputDesktop(0, false, Switch);
    Must(before != IntPtr.Zero, "the desktop on the screen can't be opened");
    var own = CreateDesktopW("taskto-check", IntPtr.Zero, IntPtr.Zero, 0, All, IntPtr.Zero);
    Must(own != IntPtr.Zero, "no desktop could be made");
    Must(SwitchDesktop(own), "the new desktop can't be shown");
    try {
      var startup = new Startup { desktop = "winsta0\\taskto-check" };
      startup.size = Marshal.SizeOf<Startup>();
      var command = new StringBuilder("\"" + program + "\" " + arguments, 4096);
      Must(CreateProcessW(program, command, IntPtr.Zero, IntPtr.Zero, false, NoConsole, IntPtr.Zero, null, ref startup, out var started), "the check can't start");
      using var process = Process.GetProcessById(started.processId);
      var kept = process.Handle;
      CloseHandle(started.thread);
      CloseHandle(started.process);
      if (process.WaitForExit(milliseconds)) return process.ExitCode;
      process.Kill(true);
      return -1;
    } finally {
      SwitchDesktop(before);
    }
  }
}
'@
  $log = Join-Path $env:TEMP 'own-desktop.log'
  $run = "try { & '$PSCommandPath' -Program '$Program' -WindowCheck '$WindowCheck' *> '$log'; exit 0 } catch { `$_ *>> '$log'; exit 1 }"
  $code = [OwnDesktop]::Run((Get-Process -Id $PID).Path, "-NoProfile -ExecutionPolicy Bypass -Command `"$run`"", 200000)
  Get-Content $log -ErrorAction SilentlyContinue
  if ($code -ne 0) { throw "the check on a desktop of its own ended with $code" }
  return
}

Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Drawing
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;

public static class Desk {
  [StructLayout(LayoutKind.Sequential)]
  public struct Rect { public int Left, Top, Right, Bottom; }
  [StructLayout(LayoutKind.Sequential)]
  public struct Point { public int X, Y; }
  [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(Point point);
  [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr window, uint which);
  [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint how);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowTextW(IntPtr window, StringBuilder text, int size);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassNameW(IntPtr window, StringBuilder text, int size);
  public static IntPtr At(int x, int y) { return GetAncestor(WindowFromPoint(new Point { X = x, Y = y }), 2); }
  public static string Name(IntPtr window) {
    var title = new StringBuilder(200);
    var kind = new StringBuilder(200);
    GetWindowTextW(window, title, 200);
    GetClassNameW(window, kind, 200);
    return "'" + title + "' (" + kind + ")";
  }
  public static void Raise(IntPtr window) {
    SetWindowPos(window, new IntPtr(-1), 0, 0, 0, 0, 0x13);
    SetWindowPos(window, new IntPtr(-2), 0, 0, 0, 0, 0x13);
  }
  [DllImport("user32.dll", CharSet = CharSet.Unicode)]
  public static extern IntPtr FindWindowExW(IntPtr parent, IntPtr after, string kind, string title);
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr window);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr window, out Rect rect);
  [DllImport("user32.dll")] public static extern bool MoveWindow(IntPtr window, int x, int y, int width, int height, bool paint);
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern IntPtr GetClassLongPtrW(IntPtr window, int what);
  [DllImport("user32.dll")] public static extern bool PostMessageW(IntPtr window, uint message, IntPtr w, IntPtr l);
  [DllImport("user32.dll")] public static extern IntPtr SendMessageW(IntPtr window, uint message, IntPtr w, IntPtr l);
  [DllImport("user32.dll")] public static extern int GetMenuItemCount(IntPtr menu);
  [DllImport("user32.dll")] public static extern IntPtr GetMenu(IntPtr window);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)]
  public static extern int GetMenuStringW(IntPtr menu, uint item, StringBuilder text, int size, uint how);
  [DllImport("user32.dll")] public static extern bool GetMenuItemRect(IntPtr window, IntPtr menu, uint item, out Rect rect);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] static extern void mouse_event(uint flags, int x, int y, uint data, UIntPtr extra);
  public static void Click(int x, int y) {
    SetCursorPos(x, y);
    System.Threading.Thread.Sleep(200);
    mouse_event(2, 0, 0, 0, UIntPtr.Zero);
    System.Threading.Thread.Sleep(50);
    mouse_event(4, 0, 0, 0, UIntPtr.Zero);
  }
}
'@
$none = [IntPtr]::Zero
$messageOnly = [IntPtr]-3
$classIcon = -14
$closeWindow = 0x0010
$trayMessage = 0x0401
$rightButtonUp = 0x0205
$getMenu = 0x01E1
$byPosition = 0x0400

function Assert($ok, $text) { if (-not $ok) { throw $text } }
function Wait-For($seconds, $text, [scriptblock]$look) {
  for ($end = (Get-Date).AddSeconds($seconds); (Get-Date) -lt $end; Start-Sleep -Milliseconds 300) {
    $found = & $look
    if ($found) { return $found }
  }
  throw "in $seconds seconds: $text"
}
function Get-TriesOver { @(Select-String -Path $said -SimpleMatch 'the page is done following its link by itself' -ErrorAction SilentlyContinue).Count }
function Find-Shown($process, $name) {
  $elements = [Windows.Automation.AutomationElement]
  $of = [Windows.Automation.PropertyCondition]::new($elements::ProcessIdProperty, $process)
  $called = [Windows.Automation.PropertyCondition]::new($elements::NameProperty, $name)
  foreach ($top in $elements::RootElement.FindAll('Children', $of)) {
    $found = $top.FindFirst('Descendants', $called)
    if ($found -and $found.Current.IsEnabled -and -not $found.Current.IsOffscreen) { return $found }
  }
}
function Show-Seen($process) {
  Write-Output "the settings are $(Get-Content $settings -Raw -ErrorAction SilentlyContinue)"
  $running = @(Get-CimInstance Win32_Process -Filter "Name='taskto-desktop.exe'")
  foreach ($one in $running) { Write-Output "process $($one.ProcessId) of $($one.ParentProcessId): $($one.CommandLine)" }
  if (-not ($running.CommandLine -like '* -window *')) { Write-Output "no process of the taskto window: the press didn't reach the app, or the app started none" }
  Write-Output "in front: $([Desk]::Name([Desk]::GetForegroundWindow()))"
  foreach ($top in [Windows.Automation.AutomationElement]::RootElement.FindAll('Children', [Windows.Automation.Condition]::TrueCondition)) {
    $its = $top.Current
    Write-Output "window '$($its.Name)' $($its.ClassName) of $($its.ProcessId) at $($its.BoundingRectangle)"
    if ($its.ProcessId -ne $process) { continue }
    foreach ($part in @($top.FindAll('Descendants', [Windows.Automation.Condition]::TrueCondition)) | Select-Object -First 80) {
      $its = $part.Current
      Write-Output "  $($its.ControlType.ProgrammaticName) '$($its.Name)' enabled=$($its.IsEnabled) offscreen=$($its.IsOffscreen) at $($its.BoundingRectangle)"
    }
  }
}
function Get-Owner($window) {
  $owner = [uint32]0
  $null = [Desk]::GetWindowThreadProcessId($window, [ref]$owner)
  $owner
}
function Click-At($x, $y) {
  $covered = $null
  for ($end = (Get-Date).AddSeconds(20); (Get-Owner ([Desk]::At($x, $y))) -ne $app.Id; Start-Sleep -Milliseconds 300) {
    $covered = "$([Desk]::Name([Desk]::At($x, $y))) of $((Get-Process -Id (Get-Owner ([Desk]::At($x, $y))) -ErrorAction SilentlyContinue).ProcessName)"
    if ((Get-Date) -gt $end) { throw "$covered covers the app at $x,$y, and a click would go to it" }
    [Desk]::Raise($panel)
  }
  if ($covered) { Write-Output "$covered covered the app at $x,$y, and the panel was raised" }
  [Desk]::Click($x, $y)
}
function Click-On($element) {
  $box = $element.Current.BoundingRectangle
  Click-At ([int]($box.X + $box.Width / 2)) ([int]($box.Y + $box.Height / 2))
}
function Get-TasktoWindow {
  $window = [Desk]::FindWindowExW($none, $none, 'TasktoWindow', [NullString]::Value)
  if ($window -ne $none) { $window }
}
function Open-TrayMenu($process) {
  $asked = $false
  $at = $none
  while (($at = [Desk]::FindWindowExW($messageOnly, $at, 'WailsWebviewWindow', [NullString]::Value)) -ne $none) {
    if ((Get-Owner $at) -eq $process) { $asked = [Desk]::PostMessageW($at, $trayMessage, $none, [IntPtr]$rightButtonUp) -or $asked }
  }
  $asked
}
function Find-MenuItem($name) {
  $shown = [Desk]::FindWindowExW($none, $none, '#32768', [NullString]::Value)
  if ($shown -eq $none) { return }
  $menu = [Desk]::SendMessageW($shown, $getMenu, $none, $none)
  for ($i = 0; $i -lt [Desk]::GetMenuItemCount($menu); $i++) {
    $text = [Text.StringBuilder]::new(200)
    $null = [Desk]::GetMenuStringW($menu, $i, $text, 200, $byPosition)
    $box = [Desk+Rect]::new()
    if ("$text" -eq $name -and [Desk]::GetMenuItemRect($none, $menu, $i, [ref]$box)) { return $box }
  }
}
function Open-FromFrame($window) {
  $menu = [Desk]::GetMenu($window)
  Assert ($menu -ne $none) 'the window has no control in its frame'
  $box = [Desk+Rect]::new()
  Assert ([Desk]::GetMenuItemRect($window, $menu, 0, [ref]$box)) 'the control in the frame has no place'
  $x, $y = [int](($box.Left + $box.Right) / 2), [int](($box.Top + $box.Bottom) / 2)
  for ($end = (Get-Date).AddSeconds(20); [Desk]::At($x, $y) -ne $window; Start-Sleep -Milliseconds 300) {
    if ((Get-Date) -gt $end) { throw "$([Desk]::Name([Desk]::At($x, $y))) covers the control in the frame" }
    [Desk]::Raise($window)
  }
  [Desk]::Click($x, $y)
}
function Test-Painted($x, $y) {
  $picture = [Drawing.Bitmap]::new(40, 40)
  $screen = [Drawing.Graphics]::FromImage($picture)
  $screen.CopyFromScreen($x - 20, $y - 20, 0, 0, $picture.Size)
  $screen.Dispose()
  foreach ($at in @(0, 0), @(39, 0), @(20, 20), @(0, 39), @(39, 39)) {
    $dot = $picture.GetPixel($at[0], $at[1])
    if ($dot.R -gt 40 -or [Math]::Abs($dot.G - 160) -gt 30 -or [Math]::Abs($dot.B - 64) -gt 30) { return $false }
  }
  $true
}
function Assert-Opened($by) {
  $window = Wait-For 30 "$by started no window" { Get-TasktoWindow }
  $null = Wait-For 30 "the window $by opened is not visible" { [Desk]::IsWindowVisible($window) }
  $box = [Desk+Rect]::new()
  $null = Wait-For 45 "the page of the window $by opened is not painted" {
    $null = [Desk]::GetWindowRect($window, [ref]$box)
    Test-Painted ([int](($box.Left + $box.Right) / 2)) ([int](($box.Top + $box.Bottom) / 2))
  }
  Write-Output "${by}: the window is visible and its page is painted"
}
function Assert-Front($by, $window, [scriptblock]$press) {
  $null = [Desk]::MoveWindow($window, 0, 350, 760, 350, $true)
  $null = Wait-For 20 'the moved window is not painted' { Test-Painted 380 550 }
  Click-At 300 12
  $null = Wait-For 10 'the panel did not come in front of the window' { -not (Test-Painted 380 550) }
  & $press
  $null = Wait-For 10 "a second press in $by did not bring the window to the front" { (Test-Painted 380 550) -and [Desk]::GetForegroundWindow() -eq $window }
  Assert ((Get-TasktoWindow) -eq $window) "a second press in $by opened another window"
  Write-Output "${by}, a second press: the same window is in front, with the keyboard"
}

$said = Join-Path $env:TEMP 'served.txt'
$settings = Join-Path $env:APPDATA 'taskto-desktop\settings.json'
$server = Start-Process $WindowCheck '-serve' -RedirectStandardOutput $said -PassThru -WindowStyle Hidden
try {
  $address = Wait-For 20 'the page is not served' { Get-Content $said -TotalCount 1 -ErrorAction SilentlyContinue }
  Set-Content $settings (ConvertTo-Json @{ server = $address })
  $app = Start-Process $Program -PassThru
  $null = $app.Handle

  Assert-Opened 'the start'
  Assert (-not (Find-Shown $app.Id 'Open taskto.ai')) 'the start showed This computer too'
  Open-FromFrame (Get-TasktoWindow)
  $button = Wait-For 60 'the panel shows no Open taskto.ai' { Find-Shown $app.Id 'Open taskto.ai' }
  $app.Refresh()
  $panel = $app.MainWindowHandle
  Assert ($panel -ne $none) 'the panel has no window'
  Write-Output 'the control in the frame of the window: This computer is shown'
  $null = [Desk]::PostMessageW((Get-TasktoWindow), $closeWindow, $none, $none)
  $null = Wait-For 20 'the window did not close' { -not (Get-TasktoWindow) }
  $null = [Desk]::MoveWindow($panel, 0, 0, 760, 700, $true)
  Start-Sleep 1
  $pressPanel = { Click-On $button }
  $pressTray = {
    $null = [Desk]::SetCursorPos(500, 600)
    Assert (Open-TrayMenu $app.Id) 'the app has no tray'
    $place = Wait-For 20 'the tray menu shows no Open taskto' { Find-MenuItem 'Open taskto' }
    Click-At ([int](($place.Left + $place.Right) / 2)) ([int](($place.Top + $place.Bottom) / 2))
  }
  & $pressPanel
  Assert-Opened 'the panel'
  $window = Get-TasktoWindow
  Assert ([Desk]::GetClassLongPtrW($window, $classIcon) -ne $none) 'the window has no icon'
  Assert-Front 'the panel' $window $pressPanel

  $null = [Desk]::PostMessageW($window, $closeWindow, $none, $none)
  $null = Wait-For 20 'the window did not close' { -not (Get-TasktoWindow) }
  & $pressTray
  Assert-Opened 'the tray'
  Assert-Front 'the tray' (Get-TasktoWindow) $pressTray

  $null = [Desk]::PostMessageW((Get-TasktoWindow), $closeWindow, $none, $none)
  $null = Wait-For 20 'the window did not close' { -not (Get-TasktoWindow) }
  $triesBefore = Get-TriesOver
  $second = Start-Process $Program -PassThru
  Assert-Opened 'a second start'
  Assert ($second.WaitForExit(20000)) 'the second start did not hand over to the app that runs'

  $question = 'Connect this computer?'
  # The page follows its link by script for some seconds, which must bring nothing. A press meanwhile can lose
  # its mark of a person's to the script's navigation, and then the window refuses it, as it should.
  $null = Wait-For 40 'the page did not finish following its link by itself' { (Get-TriesOver) -gt $triesBefore }
  Start-Sleep 3
  Assert (-not (Find-Shown $app.Id $question)) 'the page asked to connect this computer, and nobody pressed its link'
  $window = Get-TasktoWindow
  $box = [Desk+Rect]::new()
  $null = [Desk]::GetWindowRect($window, [ref]$box)
  $x, $y = [int](($box.Left + $box.Right) / 2), [int](($box.Top + $box.Bottom) / 2)
  for ($end = (Get-Date).AddSeconds(20); [Desk]::At($x, $y) -ne $window; Start-Sleep -Milliseconds 300) {
    if ((Get-Date) -gt $end) { throw "$([Desk]::Name([Desk]::At($x, $y))) covers the link in the page" }
    [Desk]::Raise($window)
  }
  Write-Output "$((Get-Date).ToUniversalTime().ToString('HH:mm:ss.fff')) the link is pressed at $x,$y, with $([Desk]::Name([Desk]::GetForegroundWindow())) in front"
  [Desk]::Click($x, $y)
  $null = Wait-For 30 'a press on the pairing link of the page did not bring the question' { Find-Shown $app.Id $question }
  Write-Output 'the pairing link of the page, pressed: This computer asks whether to connect'
} catch {
  Get-Content $said -ErrorAction SilentlyContinue | Select-Object -Last 40
  if ($app) { Show-Seen $app.Id }
  throw
} finally {
  Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
  Remove-Item $settings -ErrorAction SilentlyContinue
}
