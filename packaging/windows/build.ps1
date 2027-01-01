# Builds the Windows installer: dist\openinit-<version>-windows-x64-setup.exe
# Needs Go and Inno Setup 6. usage: build.ps1 [-Version 1.3.0]
param([string]$Version = "0.0.0")
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
Set-Location "$PSScriptRoot\..\.."

$openvpn = @{ Url = "https://swupdate.openvpn.org/community/releases/OpenVPN-2.7.10-I001-amd64.msi"
  Hash = "77b20c83628280422ca04d8979ff61e5871592283231b258eec63afd1e8f3bc3" }
$divert = @{ Url = "https://github.com/basil00/WinDivert/releases/download/v2.2.2/WinDivert-2.2.2-A.zip"
  Hash = "63cb41763bb4b20f600b6de04e991a9c2be73279e317d4d82f237b150c5f3f15" }
$mihomo = @{ Url = "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.36/mihomo-windows-amd64-compatible-v1.19.36.zip"
  Hash = "db4f54de11ebc2e8dcfeb1fe5bee722a4cdcafe66c5f79fc652a55ad98911609" }

function Get-Pinned($Item, $File) {
  if (-not (Test-Path $File)) { Invoke-WebRequest $Item.Url -OutFile $File }
  if ((Get-FileHash $File -Algorithm SHA256).Hash -ne $Item.Hash) { throw "$File does not have the expected content" }
}
function Invoke-Checked { $exe, $rest = $args; & $exe @rest; if ($LASTEXITCODE) { throw "$exe failed with $LASTEXITCODE" } }

$cache = "dist\cache"; $out = "dist\windows"
if (Test-Path $out) { Remove-Item $out -Recurse -Force }
New-Item -ItemType Directory -Force $cache, "$out\licenses" | Out-Null
Get-Pinned $openvpn "$cache\openvpn.msi"
Get-Pinned $divert "$cache\windivert.zip"
Get-Pinned $mihomo "$cache\mihomo.zip"
$sig = Get-AuthenticodeSignature "$cache\openvpn.msi"
if ($sig.Status -ne "Valid" -or $sig.SignerCertificate.Subject -notmatch "OpenVPN") { throw "openvpn.msi is not signed by OpenVPN" }
Expand-Archive "$cache\windivert.zip" "$cache\windivert" -Force
Copy-Item "$cache\openvpn.msi" $out
Copy-Item "$cache\windivert\WinDivert-2.2.2-A\x64\WinDivert.dll", "$cache\windivert\WinDivert-2.2.2-A\x64\WinDivert64.sys" $out
Copy-Item "$cache\windivert\WinDivert-2.2.2-A\LICENSE" "$out\licenses\WinDivert.txt"
Expand-Archive "$cache\mihomo.zip" "$cache\mihomo" -Force
Copy-Item (Get-ChildItem "$cache\mihomo" -Filter *.exe | Select-Object -First 1).FullName "$out\mihomo.exe"
Copy-Item packaging\licenses\GPL-3.0.txt "$out\licenses\mihomo-GPL-3.0.txt"
Copy-Item LICENSE "$out\licenses\openinit.txt"
Copy-Item THIRD_PARTY_NOTICES.md "$out\licenses\"

# Icon, version information and a manifest for each program.
$env:GOOS = "windows"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
$numeric = ($Version -replace "-.*", "") + ".0"
$descriptions = @{ "openinit" = "openinit command line"; "openinitd" = "openinit service"; "openinit-gui" = "openinit" }
foreach ($name in $descriptions.Keys) {
  $manifest = if ($name -eq "openinit-gui") { "gui" } else { "cli" }
  Invoke-Checked go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --out "cmd/$name/rsrc" --icon packaging/windows/openinit.ico `
    --manifest $manifest --file-version $numeric --product-version $Version --file-description $descriptions[$name] --product-name openinit `
    --original-filename "$name.exe" --copyright "MIT License"
  $flags = "-s -w -X openinit/internal/version.String=$Version"
  if ($manifest -eq "gui") { $flags += " -H windowsgui" }
  Invoke-Checked go build -trimpath -ldflags $flags -o "$out\$name.exe" "./cmd/$name"
}

$iscc = @("${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe", "$env:ProgramFiles\Inno Setup 6\ISCC.exe") | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $iscc) { throw "Inno Setup 6 is not installed" }
Invoke-Checked $iscc /Q "/DVersion=$Version" packaging\windows\openinit.iss
Get-Item "dist\openinit-$Version-windows-x64-setup.exe"
