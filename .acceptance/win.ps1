param([string]$Phase = '')
$ErrorActionPreference = 'Stop'; $PSNativeCommandUseErrorActionPreference = $false
$shared = Join-Path $env:PUBLIC 'acc'; $account = 'tasktoqa'
if ($Phase) {
  $own = (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\$([Security.Principal.WindowsIdentity]::GetCurrent().User.Value)").ProfileImagePath
  $env:HOMEDRIVE = Split-Path $own -Qualifier; $env:HOMEPATH = Split-Path $own -NoQualifier; Set-Location $own
  $env:ACC_SHOTS = "$shared\shots"; $env:ACC_FAKE = "$shared\claude.exe"; $env:PYTHONUTF8 = '1'
  $env:ACC_TOKEN = (Get-Content "$shared\token.txt" -Raw).Trim(); $env:ACC_CODE = (Get-Content "$shared\code.txt" -Raw).Trim()
  $p = Start-Process "$shared\setup.exe" '/S' -PassThru -Wait; "installer: $($p.ExitCode)"
  & (Get-Content "$shared\python.txt" -Raw).Trim() "$shared\drive.py"
  exit $LASTEXITCODE
}
Add-Type -TypeDefinition ([regex]::Match((Get-Content desktop\packaging\check\windows.ps1 -Raw), "(?s)-TypeDefinition @'\r?\n(.*?)\r?\n'@").Groups[1].Value)
$word = 'Aa1!' + [guid]::NewGuid().ToString('N').Substring(0, 20)
New-LocalUser -Name $account -Password (ConvertTo-SecureString $word -AsPlainText -Force) | Out-Null
Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $account
icacls $shared /grant '*S-1-5-32-545:(OI)(CI)M' /T | Out-Null
$log = "$shared\shots\drive.log"
$p = [Person]::Start($account, $word, (Get-Process -Id $PID).Path, "-NoProfile -ExecutionPolicy Bypass -Command `"& '$shared\win.ps1' -Phase drive *> '$log'; exit `$LASTEXITCODE`"", $shared)
$ended = $p.WaitForExit(1000000)
Get-Content $log | Write-Host
if (-not $ended) { taskkill /T /F /PID $p.Id }
