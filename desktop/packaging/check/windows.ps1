# Installs the Windows preview installer on a throwaway runner and checks it. The runner's account is
# an administrator, which the app refuses, so everything a person does runs as a standard account made
# here; that also proves that the installer needs no elevation. The account's processes are started
# with the environment and registry Windows makes from its own profile, as at a sign-in: Start-Process
# would hand them the runner's, and every program finds the person's folders through it. Windows fills
# HOMEDRIVE and HOMEPATH from the directory the process starts in, so each phase sets those two from the
# profile, as a sign-in does.
param(
  [Parameter(Mandatory)][string]$Version,
  [Parameter(Mandatory)][string]$Installer,
  [Parameter(Mandatory)][string]$WindowCheck,
  [string]$UpdateTest = '',
  [string]$Phase = ''
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
$account = 'tasktoqa'
if ($env:GITHUB_ACTIONS -ne 'true' -and -not ($Phase -and [Environment]::UserName -eq $account)) { throw 'only for a CI runner' }

$clients = 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate'
$webview = '{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'

if (-not $Phase) {
  $shared = Join-Path $env:PUBLIC 'taskto-check'
  New-Item -ItemType Directory $shared | Out-Null
  Copy-Item $Installer (Join-Path $shared 'setup.exe')
  Copy-Item $WindowCheck (Join-Path $shared 'windowcheck.exe')
  Copy-Item $PSCommandPath (Join-Path $shared 'check.ps1')
  if ($UpdateTest) { Copy-Item -Recurse $UpdateTest (Join-Path $shared 'update-test') }
  Copy-Item (Join-Path $PSScriptRoot 'windows-open.ps1') $shared
  icacls $shared /grant '*S-1-5-32-545:(OI)(CI)M' | Out-Null
  $word = 'Aa1!' + [guid]::NewGuid().ToString('N').Substring(0, 20)
  $secret = ConvertTo-SecureString $word -AsPlainText -Force
  New-LocalUser -Name $account -Password $secret | Out-Null
  Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $account

  Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;

public static class Person {
  [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
  struct Startup {
    public int size; public string reserved, desktop, title;
    public int x, y, width, height, columns, rows, fill, flags;
    public short show, extra;
    public IntPtr extraData, input, output, error;
  }
  [StructLayout(LayoutKind.Sequential)]
  struct Started { public IntPtr process, thread; public int processId, threadId; }

  [DllImport("advapi32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
  static extern bool CreateProcessWithLogonW(string user, string domain, string password, int logon, string program,
    StringBuilder command, int flags, IntPtr environment, string directory, ref Startup startup, out Started started);
  [DllImport("kernel32.dll")]
  static extern bool CloseHandle(IntPtr handle);

  const int WithProfile = 1;

  public static Process Start(string user, string password, string program, string arguments, string directory) {
    var startup = new Startup();
    startup.size = Marshal.SizeOf<Startup>();
    var command = new StringBuilder("\"" + program + "\" " + arguments, 1024);
    if (!CreateProcessWithLogonW(user, ".", password, WithProfile, program, command, 0, IntPtr.Zero, directory, ref startup, out var started))
      throw new Win32Exception(Marshal.GetLastWin32Error());
    var process = Process.GetProcessById(started.processId);
    var kept = process.Handle;
    CloseHandle(started.thread);
    CloseHandle(started.process);
    return process;
  }
}
'@

  function Invoke-AsPerson([string]$name, [int]$milliseconds = 240000) {
    $log = Join-Path $shared "$name.log"
    $run = "& '$shared\check.ps1' -Version '$Version' -Installer '$shared\setup.exe' -WindowCheck '$shared\windowcheck.exe' -Phase $name *> '$log'; exit `$LASTEXITCODE"
    $p = [Person]::Start($account, $word, (Get-Process -Id $PID).Path, "-NoProfile -ExecutionPolicy Bypass -Command `"$run`"", $shared)
    $ended = $p.WaitForExit($milliseconds)
    if (Test-Path $log) { Get-Content $log | Write-Host }
    if (-not $ended) { taskkill /T /F /PID $p.Id; throw "$name did not end" }
    if ($p.ExitCode -ne 0) { throw "$name failed with $($p.ExitCode)" }
  }

  Invoke-AsPerson install
  Invoke-AsPerson open
  Write-Host "== nothing went to the runner's own profile"
  foreach ($stray in "$env:LOCALAPPDATA\Programs\taskto-desktop", "$env:LOCALAPPDATA\taskto", "$env:APPDATA\taskto-desktop",
    "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\taskto.lnk", 'HKCU:\Software\Classes\taskto',
    'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.taskto.desktop') {
    if (Test-Path $stray) { throw "$stray is in the runner's own profile" }
  }
  $kept = @()
  foreach ($root in 'Clients', 'ClientState') {
    if (Test-Path "$clients\$root\$webview") { Rename-Item "$clients\$root\$webview" "$webview-away"; $kept += $root }
  }
  if (-not $kept) { throw 'this runner has no WebView2 to take away' }
  try { Invoke-AsPerson nowebview } finally {
    foreach ($root in $kept) { Rename-Item "$clients\$root\$webview-away" $webview }
  }
  if ($UpdateTest) { Invoke-AsPerson update 1200000 }
  Invoke-AsPerson uninstall
  Write-Host '== all checks passed'
  exit 0
}

trap { Write-Output "FAILED: $_"; Write-Output $_.ScriptStackTrace; exit 1 }
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$own = (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\$sid").ProfileImagePath
Write-Output "profile: $own"
if ($env:USERPROFILE -ne $own) { throw "USERPROFILE is $env:USERPROFILE" }
foreach ($name in 'LOCALAPPDATA', 'APPDATA', 'TEMP', 'TMP') {
  $value = [Environment]::GetEnvironmentVariable($name)
  if ($value -notlike "$own\*") { throw "$name is $value" }
}
$env:HOMEDRIVE = Split-Path $own -Qualifier
$env:HOMEPATH = Split-Path $own -NoQualifier
Set-Location $own

$app = Join-Path $env:LOCALAPPDATA 'Programs\taskto-desktop'
$program = Join-Path $app 'taskto-desktop.exe'
$scheme = 'HKCU:\Software\Classes\taskto'
$entry = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.taskto.desktop'
$shortcut = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\taskto.lnk'
$state = @{
  (Join-Path $env:LOCALAPPDATA 'taskto\node\kept-credential')   = 'pairing'
  (Join-Path $env:APPDATA 'taskto-desktop\kept-settings.json')  = 'settings'
  (Join-Path $env:APPDATA 'taskto-desktop\window\kept-cookies') = 'cookies'
}
$link = 'taskto://pair?server=https%3A%2F%2Ftaskto.invalid&code=AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA'

function Step($text) { Write-Output "== $text" }
function Assert($ok, $text) { if (-not $ok) { throw $text } }
function Assert-Kept($what) {
  foreach ($file in $state.Keys) { Assert ((Test-Path $file) -and (Get-Content $file) -eq $state[$file]) "$what changed $file" }
}
function Install { $p = Start-Process $Installer '/S' -PassThru; $null = $p.Handle; $p.WaitForExit(); $p.ExitCode }
function Check { & $WindowCheck -app $program @args; Assert ($LASTEXITCODE -eq 0) "windowcheck $args failed" }
function Stop-App {
  Get-Process taskto-desktop -ErrorAction SilentlyContinue | Where-Object Path -eq $program | Stop-Process -Force
  Start-Sleep 3
}

switch ($Phase) {
  install {
    Step 'the account is a standard one'
    $me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
    Assert (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) 'the account is an administrator'
    # The node reads its folder only when it is private, as the node itself makes it.
    foreach ($folder in 'taskto', 'taskto\node') {
      $folder = Join-Path $env:LOCALAPPDATA $folder
      New-Item -ItemType Directory $folder | Out-Null
      icacls $folder /inheritance:r /grant:r "*${sid}:F" '*S-1-5-18:F' '*S-1-5-32-544:F' | Out-Null
      Assert ($LASTEXITCODE -eq 0) "$folder can't be made private"
    }
    foreach ($file in $state.Keys) {
      New-Item -ItemType Directory -Force (Split-Path $file) | Out-Null
      Set-Content $file $state[$file]
    }

    Step 'install for this account'
    Assert ((Install) -eq 0) 'the installer failed'
    foreach ($file in 'taskto-desktop.exe', 'taskto.exe', 'uninstall.exe', 'LICENSE.txt') { Assert (Test-Path (Join-Path $app $file)) "$file is not installed" }
    Assert (Test-Path $shortcut) 'there is no Start menu entry'
    Check -version $Version
    Assert ((& (Join-Path $app 'taskto.exe') --version) -eq $Version) 'the node has another version'
    Assert ((Get-ItemProperty $entry).DisplayVersion -eq $Version) 'Installed apps shows another version'
    Assert ((Get-Item "$scheme\shell\open\command").GetValue('') -eq "`"$program`" -- `"%1`"") 'taskto:// opens something else'
    Assert ($null -ne (Get-Item $scheme).GetValue('URL Protocol')) 'taskto is not registered as a scheme'

    $hive = "Registry::HKEY_USERS\$sid"
    Assert ((Get-ItemProperty "$hive\Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.taskto.desktop").InstallLocation -eq $app) "the entry is not in this account's registry"
    Assert (Test-Path "${hive}_Classes\taskto") "the scheme is not in this account's registry"

    Step 'the taskto window opens, and ends with the app'
    Check

    Step 'a taskto:// link starts the app, which stays up'
    Start-Process $link
    for ($i = 0; $i -lt 30 -and -not (Get-Process taskto-desktop -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    Start-Sleep 8
    $running = @(Get-CimInstance Win32_Process -Filter "Name='taskto-desktop.exe'" | Where-Object CommandLine -like '*taskto://pair*')
    Assert ($running.Count -eq 1) "the link started $($running.Count) apps: $((Get-CimInstance Win32_Process -Filter "Name='taskto-desktop.exe' OR Name='OpenWith.exe'").CommandLine -join '; ')"

    Step 'the installer and the uninstaller leave a running app alone'
    Assert ((Install) -ne 0) 'the installer replaced a running app'
    Start-Process (Join-Path $app 'uninstall.exe') '/S' -Wait
    Start-Sleep 3
    Assert (Test-Path $program) 'the uninstaller removed a running app'
    $asked = (Get-Process -Id $running[0].ProcessId).CloseMainWindow()
    Start-Sleep 3
    Write-Output "asked its window to close: $asked"
    Assert ((Install) -ne 0) 'the installer replaced an app whose window was closed'
    Assert (Get-Process -Id $running[0].ProcessId) 'the app did not stay up'
    Stop-App

    Step 'install again over it, as an upgrade does'
    Set-ItemProperty $entry DisplayVersion older
    Set-Content (Join-Path $app 'LICENSE.txt') older
    Assert ((Install) -eq 0) 'the upgrade failed'
    Assert ((Get-ItemProperty $entry).DisplayVersion -eq $Version) 'the upgrade did nothing'
    Assert ((Get-Content (Join-Path $app 'LICENSE.txt') -TotalCount 1) -ne 'older') 'the upgrade kept an old file'
    Check -panel
    Stop-App
    Assert-Kept 'the upgrade'
  }
  open {
    Step 'Open taskto.ai, in the panel and in the tray, shows the painted window, and brings it to the front'
    try { & (Join-Path $PSScriptRoot 'windows-open.ps1') -Program $program -WindowCheck $WindowCheck -OwnDesktop:($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') } finally { Stop-App }
    Assert-Kept 'opening the window'
  }
  nowebview {
    Step 'without WebView2 the app says so'
    $said = Join-Path $env:TEMP 'said.txt'
    $p = Start-Process $program -RedirectStandardError $said -PassThru
    for ($i = 0; $i -lt 30 -and -not (Get-Item $said).Length; $i++) { Start-Sleep 1 }
    Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep 1
    Assert ((Get-Content $said -Raw) -like '*WebView2 Runtime*Install it from https://developer.microsoft.com/*') "the app said: $(Get-Content $said -Raw)"
    Assert ((Install) -eq 0) 'the installer needs WebView2'
  }
  update {
    Step 'a real install updates itself, goes back from a broken version, and updates on quit and at the next start'
    $test = Join-Path (Split-Path $Installer) 'update-test'
    $Installer = Join-Path $test 'taskto-desktop_v0.0.1_windows_x64_setup.exe'
    Assert ((Install) -eq 0) 'the version to update from does not install'
    & (Join-Path $test 'updatecheck.exe') -kind setup -packages $test -app $program -target $app -node-program (Join-Path $app 'taskto.exe') `
      -data (Join-Path $env:APPDATA 'taskto-desktop') -updates (Join-Path $env:LOCALAPPDATA 'taskto-desktop\updates') -node (Join-Path $env:LOCALAPPDATA 'taskto\node')
    Assert ($LASTEXITCODE -eq 0) 'the update failed'
    Assert ((Get-ItemProperty $entry).DisplayVersion -eq 'v0.0.5') "Installed apps shows $((Get-ItemProperty $entry).DisplayVersion)"
    $once = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\RunOnce' -ErrorAction SilentlyContinue
    Assert (-not $once.'taskto-desktop-update') 'the update still waits for the next sign-in'
    Stop-App
    Assert-Kept 'the update'
  }
  uninstall {
    Step 'uninstall'
    $command = (Get-ItemProperty $entry).QuietUninstallString
    Assert ($command -eq "`"$(Join-Path $app 'uninstall.exe')`" /S") "the uninstall command is $command"
    Start-Process (Join-Path $app 'uninstall.exe') '/S' -Wait
    for ($i = 0; $i -lt 20 -and (Test-Path $app); $i++) { Start-Sleep 1 }
    foreach ($gone in $app, $shortcut, $scheme, $entry) { Assert (-not (Test-Path $gone)) "$gone is still there" }
    Assert-Kept 'the uninstaller'
  }
}
exit 0
