# Installs Mainplane on Windows.
# No argument: the mainplane CLI only. An API key (mp_key_...): the CLI, logged in.
# A network name and device code, or a join token: this machine becomes a worker.
# server: the Mainplane server as a system service. This machine becomes the worker admin,
#   and the CLI is logged in. The server picks up provider API keys set in this shell.
# Flags after server: quickstart opens the setup in the terminal UI. -NoPointer skips
#   pointer.mainplane.ai. -NoAdmin makes no admin worker. -Url <url>: your own proxy, no tunnel.
# Run it as yourself, not as administrator. The login and the API keys belong to you.
#   It shows a UAC prompt itself when it needs one.
# The release writes the binary hashes into this script, which GitHub serves.
#   The script checks the binaries from dl.mainplane.ai against them.
#   & ([scriptblock]::Create((irm https://github.com/mainplane-ai/mainplane/releases/download/@VERSION@/install.ps1))) [api key | <network> <device code> | join token | server [quickstart] [-NoPointer] [-NoAdmin] [-Url <url>]]
#
# Here are the steps for setting up Mainplane:
# 1. Identify the correct roles for the machines you control. One Mainplane server: this runs the
#    mesh network, holds agent state and secrets. The server is lightweight; it is the control
#    plane. Best if on an always-on machine, can host shared file drives if Linux. Commonly: Hetzner
#    VPS, Mac mini, $200 refurbished OptiPlex Micro with Ubuntu Server.  Many Mainplane workers:
#    agents run terminal commands on them. Any machine where a coding agent already runs, or that an
#    agent can ssh to, is already trusted with agents, so it makes sense as a worker. The server is
#    also a worker by default (unless -NoAdmin is used in install), so a Mainplane agent with the
#    admin worker can manage the server machine. This step is complete when you know which machine
#    should be the server and which should be the workers.
#
# 2. Run the install command on the server machine. Understand whether you have sudo to know if this
#    step requires user assistance. It asks for sudo on Linux/macOS, UAC on Windows. Run as normal
#    user, not with sudo. As root (common on a fresh VPS), it needs no sudo. Keep the default tunnel
#    unless the user asks for local-only. On success it prints a web UI link (with the key) and
#    worker install commands for each OS. This step is complete when you see these.
#
# 3. Run the printed worker install command on each worker machine. The worker
#    install also asks for sudo or UAC. On success it prints the installed version. The machine will
#    join in under one minute, and will appear when `mainplane workers` is run on the server
#    machine.
#
# 4. Connect a provider. Mainplane is not set up without a provider connected. Fastest method: API
#    keys in the server's environment during install are used automatically like other harnesses.
#    Best value: a coding subscription, see mainplane.ai/docs/providers.
#
# 5. Optional: If user wishes to use Mainplane directly: Display web UI via the link from step 2 in
#    the user's browser, or the TUI via running `mainplane` in a terminal. Or return the full link
#    (with key) to the user to open in their own browser or phone. Either way, put the full link in
#    your final answer. The user needs it to use Mainplane.
#
# 6. Optional: drive Mainplane agents yourself from the CLI and delegate whole projects to them; see
#    `mainplane --help`.
param([Parameter(Position = 0)][string]$Token, [Parameter(Position = 1)][string]$Code, [string]$Url, [switch]$NoPointer, [switch]$NoAdmin)
$ErrorActionPreference = 'Stop'
$quick = $Token -eq 'server' -and $Code -eq 'quickstart'
$withUrl = $PSBoundParameters.ContainsKey('Url')
$flags = $withUrl -or $NoPointer -or $NoAdmin
if (($Token -and !$Code -and $Token -ne 'server' -and $Token -notlike 'mp_key_*' -and $Token -notlike 'mp_join_*') -or ($flags -and ($Token -ne 'server' -or ($Code -and !$quick)))) {
  throw 'usage: install.ps1 [api key | <network> <device code> | join token | server [quickstart] [-NoPointer] [-NoAdmin] [-Url <url>]]'
}
$ProgressPreference = 'SilentlyContinue'
# The release fills in the version and the binary hashes.
# An unstamped copy (run from the repo) runs the latest release's script instead.
# The split '@VER' + 'SION@' keeps the stamp from replacing this check.
if ('@VERSION@' -eq '@VER' + 'SION@') {
  foreach ($n in 1..3) {
    try { $s = Invoke-RestMethod https://github.com/mainplane-ai/mainplane/releases/latest/download/install.ps1; break } catch { if ($n -eq 3) { throw } }
    Start-Sleep $n
  }
  & ([scriptblock]::Create($s)) @PSBoundParameters
  return
}
$dl = 'https://dl.mainplane.ai/@VERSION@'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$d = New-Item -ItemType Directory (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid()))
function Download($url, $out) {
  foreach ($n in 1..3) {
    try { Invoke-WebRequest $url -OutFile $out -UseBasicParsing; return } catch { if ($n -eq 3) { throw } }
    Start-Sleep $n
  }
}
$sums = @'
@SHA256SUMS@
'@ -split '\r?\n'
function Fetch($name) {
  $f = "$name-windows-$arch.exe"
  $t = Join-Path $d "$name.exe"
  Write-Host "downloading $name @VERSION@"
  Download "$dl/$f" $t
  $want = ($sums | Where-Object { $_ -match " $([regex]::Escape($f))$" }) -split ' ' | Select-Object -First 1
  if ($want -ne (Get-FileHash $t).Hash.ToLower()) { throw "$f does not match SHA256SUMS" }
  $t
}
if ($Token -eq 'server' -and (!$Code -or $quick)) {
  # mainplane-server install looks for mainplane.exe in the same folder.
  Fetch mainplane | Out-Null
  & (Fetch mainplane-server) install @(if ($quick) { 'quickstart' }) @(if ($NoPointer) { '--no-pointer' }) @(if ($NoAdmin) { '--no-admin' }) @(if ($withUrl) { '--url', $Url })
  if ($LASTEXITCODE) { exit $LASTEXITCODE }
  $bin = "$env:ProgramFiles\mainplane"
} elseif ($Code -or $Token -like 'mp_join_*') {
  & (Fetch mainplane) install $Token @(if ($Code) { $Code })
  if ($LASTEXITCODE) { exit $LASTEXITCODE }
  $bin = "$env:ProgramFiles\mainplane"
} else {
  # An existing mainplane.exe is kept. In Program Files, a worker or server install owns and updates it.
  $bin = "$env:ProgramFiles\mainplane", "$env:LOCALAPPDATA\Programs\mainplane" | Where-Object { Test-Path "$_\mainplane.exe" } | Select-Object -First 1
  if ($bin) {
    if (!$Token) { Write-Output "mainplane is installed: $bin\mainplane.exe" }
  } else {
    $bin = "$env:LOCALAPPDATA\Programs\mainplane"
    New-Item -ItemType Directory -Force $bin | Out-Null
    Move-Item -Force (Fetch mainplane) "$bin\mainplane.exe"
    $p = [string][Environment]::GetEnvironmentVariable('Path', 'User')
    if (($p -split ';') -notcontains $bin) {
      [Environment]::SetEnvironmentVariable('Path', "$($p.TrimEnd(';'));$bin".TrimStart(';'), 'User')
    }
    Write-Output 'mainplane @VERSION@ installed'
  }
}
if (($env:Path -split ';') -notcontains $bin) { $env:Path += ";$bin" }
Remove-Item -Recurse $d
if ($Token -like 'mp_key_*') {
  & "$bin\mainplane.exe" login $Token
  if ($LASTEXITCODE) { exit $LASTEXITCODE }
}
