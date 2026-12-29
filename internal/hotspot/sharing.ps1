$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$in = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadLine())) | ConvertFrom-Json
try {
  $share = New-Object -ComObject HNetCfg.HNetShare
  $found = @{}
  foreach ($c in $share.EnumEveryConnection) {
    $name = $share.NetConnectionProps.Invoke($c).Name
    $config = $share.INetSharingConfigurationForINetConnection.Invoke($c)
    if ($config.SharingEnabled) { $config.DisableSharing() }
    $found[$name] = $config
  }
  if ($in.enable -eq 'yes') {
    foreach ($n in $in.public, $in.private) {
      if (-not $found.ContainsKey($n)) { throw "network adapter '$n' cannot be shared" }
    }
    $found[$in.public].EnableSharing(0)
    $found[$in.private].EnableSharing(1)
  }
  'ok'
} catch { $_.Exception.Message }
