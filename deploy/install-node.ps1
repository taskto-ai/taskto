# Installs the taskto node for your own account on Windows, and pairs it.
# It downloads the release archive and SHA256SUMS, checks the archive's SHA-256, and only then
# runs the program's own `taskto node install` and `taskto node pair`. It never runs elevated
# and never fetches another script.
#
#   powershell -File install-node.ps1 -Server https://taskto.example.com [-Code CODE] [-Version vX.Y.Z]
#
# Download this script and SHA256SUMS from the release and check them before you run it:
#   (Get-FileHash install-node.ps1 -Algorithm SHA256).Hash
param(
  [Parameter(Mandatory = $true)][string]$Server,
  [string]$Code = "",
  [string]$Version = "",
  [string]$Base = "https://github.com/taskto-ai/taskto/releases"
)
$ErrorActionPreference = "Stop"

function Stop-Install($message) {
  [Console]::Error.WriteLine("install-node: $message")
  exit 1
}

Stop-Install "the Windows node is not available yet: this installer refuses until a release whose Windows build runs taskto node install and taskto node pair"

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Stop-Install "run this as yourself, not elevated" }
if (-not $Base.StartsWith("https://")) { Stop-Install "the release address must be https" }
if (-not $Server.StartsWith("https://")) { Stop-Install "the server address must be https" }
if ($Version -ne "" -and $Version -notmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') { Stop-Install "the version is vMAJOR.MINOR.PATCH" }

switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { $arch = "amd64" }
  "ARM64" { $arch = "arm64" }
  default { Stop-Install "no release is built for this processor" }
}

$from = if ($Version -ne "") { "$Base/download/$Version" } else { "$Base/latest/download" }
$work = Join-Path ([IO.Path]::GetTempPath()) ("taskto-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $work | Out-Null
try {
  $sums = Join-Path $work "SHA256SUMS"
  Invoke-WebRequest -UseBasicParsing -Uri "$from/SHA256SUMS" -OutFile $sums -MaximumRedirection 4
  $pattern = "^([0-9a-f]{64})  (taskto-node_(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*))_windows_$arch\.zip)$"
  $lines = @(Get-Content -Path $sums | Where-Object { $_ -match $pattern })
  if ($lines.Count -ne 1) { Stop-Install "the release does not list exactly one archive for windows/$arch" }
  $null = $lines[0] -match $pattern
  $want = $Matches[1]
  $name = $Matches[2]
  $found = $Matches[3]
  if ($Version -ne "" -and $found -ne $Version) { Stop-Install "the release's archive is for $found, not $Version" }
  $archive = Join-Path $work $name
  Invoke-WebRequest -UseBasicParsing -Uri "$Base/download/$found/$name" -OutFile $archive -MaximumRedirection 4
  $got = (Get-FileHash -Path $archive -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($got -ne $want) { Stop-Install "the archive's SHA-256 is not the one SHA256SUMS lists: nothing was installed" }
  $dir = Join-Path $work "program"
  Expand-Archive -Path $archive -DestinationPath $dir
  $program = Join-Path $dir "taskto.exe"
  & $program node install
  if ($LASTEXITCODE -ne 0) { Stop-Install "taskto node install failed" }
  if ($Code -ne "") { & $program node pair --server $Server --code $Code } else { & $program node pair --server $Server }
  if ($LASTEXITCODE -ne 0) { Stop-Install "taskto node pair failed" }
} finally {
  Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}
