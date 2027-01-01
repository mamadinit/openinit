# Installs the freshly built openinit and tests it against a server in WSL 2.
# This changes network settings: run it on a throw-away machine, as administrator.
# usage: run.ps1 [server|install|test|uninstall]    (default: all of them)
param([string]$Step = "all")
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
Set-Location "$PSScriptRoot\..\.."
$PSNativeCommandUseErrorActionPreference = $false
$env:WSL_UTF8 = "1"

function Fail($Title, $Text) {
  Write-Host $Text
  $t = "$Text" -replace "%", "%25" -replace "`r", "" -replace "`n", "%0A"
  Write-Host "::error title=${Title}::$t"
  exit 1
}

$server = "$PWD\dist\server"
$distro = "Ubuntu-24.04"
if ($Step -in "all", "server") {
  New-Item -ItemType Directory -Force $server | Out-Null
  Remove-Item "$server\*" -Recurse -Force
  New-Item -ItemType Directory -Force "$server\packaging" | Out-Null
  $files = @{ "server.sh" = "test\windows\server.sh"; "internet.py" = "test\windows\internet.py"; "v2ray.py" = "test\v2ray.py"; "packaging\fetch.sh" = "packaging\fetch.sh" }
  foreach ($f in $files.Keys) {  # git may have changed the line ends
    [IO.File]::WriteAllText("$server\$f", ((Get-Content $files[$f] -Raw) -replace "`r", ""))
  }

  $out = wsl --install -d $distro --no-launch --web-download 2>&1 | Out-String
  $ready = wsl -d $distro -u root -- sh -c "uname -r && apt-get update -q >/dev/null 2>&1; DEBIAN_FRONTEND=noninteractive apt-get install -yq openvpn iptables python3 openssl curl >/tmp/apt.log 2>&1 && echo READY || tail -n 20 /tmp/apt.log" 2>&1 | Out-String
  if ($ready -notmatch "READY") { Fail "WSL" "$out`n$ready`n$(wsl --list --verbose 2>&1 | Out-String)" }
  Write-Host $ready
  $inside = (wsl -d $distro -u root -- wslpath -a ($server -replace "\\", "/") | Out-String).Trim()
  $xray = wsl -d $distro -u root -- bash "$inside/packaging/fetch.sh" xray 2>&1 | Out-String
  if ($LASTEXITCODE) { Fail "Xray" $xray }
}

if ($Step -in "all", "install") {
  $setup = Get-Item dist\*-setup.exe | Select-Object -First 1
  $p = Start-Process $setup -ArgumentList "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=$PWD\dist\setup.log" -Wait -PassThru
  $service = Get-Service openinitd -ErrorAction SilentlyContinue
  if ($p.ExitCode -ne 0 -or $service.Status -ne "Running") {
    $why = & "$env:ProgramFiles\openinit\openinitd.exe" install 2>&1 | Out-String
    Fail "Setup" "exit $($p.ExitCode), service $($service.Status)`n$why`n$(Get-Content dist\setup.log -Tail 40 | Out-String)`n$(Get-Content $env:ProgramData\openinit\service.log -Tail 20 -ErrorAction SilentlyContinue | Out-String)"
  }
}

if ($Step -in "all", "test") {
  # Started here because CI ends everything a step leaves running.
  $inside = (wsl -d $distro -u root -- wslpath -a ($server -replace "\\", "/") | Out-String).Trim()
  $proc = Start-Process wsl -ArgumentList "-d", $distro, "-u", "root", "--", "bash", "$inside/server.sh", $inside `
    -RedirectStandardOutput "$server\out.log" -RedirectStandardError "$server\err.log" -PassThru -WindowStyle Hidden
  for ($i = 0; $i -lt 60 -and -not (Test-Path "$server\client.ovpn"); $i++) { Start-Sleep 1 }
  Start-Sleep 3
  if ($proc.HasExited -or -not (Test-Path "$server\client.ovpn")) {
    Fail "Test server" "$(Get-Content "$server\out.log" -Raw)`n$(Get-Content "$server\err.log" -Raw)"
  }

  go build -o dist\probe.exe ./test/windows/probe
  go build -o dist\e2e.exe ./test/windows/e2e
  if ($LASTEXITCODE) { Fail "Build" "the test program does not compile" }
  $env:SHOT = "$PWD\dist\window.png"
  Push-Location dist
  & .\e2e.exe "$server\client.ovpn" .\probe.exe
  $code = $LASTEXITCODE
  Pop-Location
  if ($code) {
    $state = wsl -d $distro -u root -- sh -c "ps ax | grep -v grep | grep -E 'openvpn|internet|xray'; ip -br addr; iptables -nvL FORWARD" 2>&1 | Out-String
    $net = Get-NetIPAddress -AddressFamily IPv4 | Format-Table InterfaceAlias, IPAddress, PrefixLength, AddressState | Out-String
    Fail "Server side" "$(Get-Content "$server\out.log" -Tail 30 | Out-String)`n$(Get-Content "$server\err.log" -Tail 10 | Out-String)`n$state`n$net"
  }
}

if ($Step -in "all", "uninstall") {
  $p = Start-Process "$env:ProgramFiles\openinit\unins000.exe" -ArgumentList "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART" -Wait -PassThru
  Start-Sleep 3
  if ($p.ExitCode -ne 0 -or (Get-Service openinitd -ErrorAction SilentlyContinue) -or (Test-Path "$env:ProgramFiles\openinit\openinitd.exe")) {
    Fail "Uninstall" "something was left behind"
  }
  Write-Host "uninstalled cleanly"
}

exit 0
