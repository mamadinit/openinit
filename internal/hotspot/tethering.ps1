$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$in = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadLine())) | ConvertFrom-Json
try {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $methods = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 }
  $generic = ($methods | Where-Object { $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' })[0]
  $action = ($methods | Where-Object { $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction' })[0]
  $null = [Windows.Networking.Connectivity.NetworkInformation, Windows.Networking.Connectivity, ContentType = WindowsRuntime]
  $null = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager, Windows.Networking.NetworkOperators, ContentType = WindowsRuntime]
  $result = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringOperationResult]

  $profile = [Windows.Networking.Connectivity.NetworkInformation]::GetInternetConnectionProfile()
  if ($null -eq $profile) { throw 'there is no network connection to share' }
  $m = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager]::CreateFromConnectionProfile($profile)

  function Run($op) {
    $t = $generic.MakeGenericMethod($result).Invoke($null, @($op))
    if (-not $t.Wait(20000)) { throw 'Mobile Hotspot did not answer' }
    if ($t.Result.Status -ne 'Success') { throw "Mobile Hotspot: $($t.Result.Status) $($t.Result.AdditionalErrorMessage)" }
  }
  if ($in.action -ne 'start') {
    if ($m.TetheringOperationalState -ne 'Off') { Run $m.StopTetheringAsync() }
  }
  if ($in.action -eq 'start') {
    if ($m.TetheringOperationalState -ne 'Off') { Run $m.StopTetheringAsync() }
    $c = $m.GetCurrentAccessPointConfiguration()
    $c.Ssid = $in.ssid
    $c.Passphrase = $in.password
    try { $c.Band = $(if ($in.band -eq '5') { 'FiveGigahertz' } else { 'TwoPointFourGigahertz' }) } catch { }
    $t = $action.Invoke($null, @($m.ConfigureAccessPointAsync($c)))
    if (-not $t.Wait(20000)) { throw 'Mobile Hotspot did not accept the settings' }
  }
  if ($in.action -ne 'stop') { Run $m.StartTetheringAsync() }
  'ok'
} catch {
  $e = $_.Exception
  while ($e.InnerException) { $e = $e.InnerException }
  $e.Message
}
