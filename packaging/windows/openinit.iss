; Inno Setup script. build.ps1 collects the files in dist\windows first.
#ifndef Version
  #define Version "0.0.0"
#endif

[Setup]
AppId={{6E0B6E57-50C1-4C1C-9C0B-0E11A1700053}
AppName=openinit
AppVersion={#Version}
AppPublisher=openinit contributors
AppPublisherURL=https://github.com/mamadinit/openinit
AppSupportURL=https://github.com/mamadinit/openinit/issues
DefaultDirName={autopf}\openinit
DisableProgramGroupPage=yes
DisableDirPage=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.17763
PrivilegesRequired=admin
OutputDir=..\..\dist
OutputBaseFilename=openinit-{#Version}-windows-x64-setup
SetupIconFile=openinit.ico
UninstallDisplayIcon={app}\openinit-gui.exe
LicenseFile=..\..\LICENSE
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
ChangesEnvironment=yes
ChangesAssociations=yes
CloseApplications=yes

[Files]
Source: "..\..\dist\windows\*"; DestDir: "{app}"; Excludes: "openvpn.msi"; Flags: ignoreversion recursesubdirs
Source: "..\..\dist\windows\openvpn.msi"; Flags: dontcopy

[Icons]
Name: "{autoprograms}\openinit"; Filename: "{app}\openinit-gui.exe"
Name: "{autodesktop}\openinit"; Filename: "{app}\openinit-gui.exe"; Tasks: desktopicon

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"

[Registry]
; Offered under "Open with"; an existing default program for .ovpn stays.
Root: HKLM; Subkey: "Software\Classes\openinit.ovpn"; ValueType: string; ValueData: "OpenVPN config"; Flags: uninsdeletekey
Root: HKLM; Subkey: "Software\Classes\openinit.ovpn\shell\open\command"; ValueType: string; ValueData: """{app}\openinit-gui.exe"" ""%1"""
Root: HKLM; Subkey: "Software\Classes\.ovpn\OpenWithProgids"; ValueType: none; ValueName: "openinit.ovpn"; Flags: uninsdeletevalue

[Run]
Filename: "{app}\openinit-gui.exe"; Description: "{cm:LaunchProgram,openinit}"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallRun]
; The window may be hidden next to the clock, where it would keep its file busy.
Filename: "{sys}\taskkill.exe"; Parameters: "/f /im openinit-gui.exe"; Flags: runhidden; RunOnceId: "window"
Filename: "{app}\openinit.exe"; Parameters: "system-proxy off"; Flags: runhidden; RunOnceId: "proxy"
Filename: "{app}\openinitd.exe"; Parameters: "uninstall"; Flags: runhidden; RunOnceId: "service"

[Code]
const
  EnvKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment';

function RunHidden(const Exe, Args: String): Integer;
begin
  if not Exec(Exe, Args, '', SW_HIDE, ewWaitUntilTerminated, Result) then
    Result := -1;
end;

function OpenVPNReady: Boolean;
var
  Dir: String;
begin
  Result := RegQueryStringValue(HKLM64, 'SOFTWARE\OpenVPN', '', Dir)
    and FileExists(AddBackslash(Dir) + 'bin\openvpn.exe')
    and FileExists(AddBackslash(Dir) + 'bin\tapctl.exe')
    and RegKeyExists(HKLM64, 'SYSTEM\CurrentControlSet\Services\tap0901');
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Result := '';
  { An older version has to let go of its files. }
  if FileExists(ExpandConstant('{app}\openinitd.exe')) then
    RunHidden(ExpandConstant('{app}\openinitd.exe'), 'uninstall');
  if not OpenVPNReady then
  begin
    ExtractTemporaryFile('openvpn.msi');
    Code := RunHidden(ExpandConstant('{sys}\msiexec.exe'),
      '/i "' + ExpandConstant('{tmp}\openvpn.msi') + '" /qn /norestart ADDLOCAL=OpenVPN,Drivers,Drivers.TAPWindows6');
    if Code = 3010 then
      NeedsRestart := True
    else if Code <> 0 then
      Result := 'OpenVPN could not be installed (error ' + IntToStr(Code) + '). Install it from openvpn.net and run this setup again.';
  end;
end;

procedure SetPath(Add: Boolean);
var
  Path, Dir: String;
begin
  Dir := ExpandConstant('{app}');
  if not RegQueryStringValue(HKLM64, EnvKey, 'Path', Path) then
    exit;
  if Add then
  begin
    if Pos(';' + Lowercase(Dir) + ';', ';' + Lowercase(Path) + ';') = 0 then
      RegWriteExpandStringValue(HKLM64, EnvKey, 'Path', Path + ';' + Dir);
  end
  else if Pos(';' + Dir, Path) > 0 then
  begin
    StringChangeEx(Path, ';' + Dir, '', True);
    RegWriteExpandStringValue(HKLM64, EnvKey, 'Path', Path);
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    SetPath(True);
    if RunHidden(ExpandConstant('{app}\openinitd.exe'), 'install') <> 0 then
      SuppressibleMsgBox('The openinit service did not start. Restart Windows; if that does not help, run "openinitd install" in an administrator terminal to see the reason.', mbError, MB_OK, IDOK);
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usPostUninstall then
    SetPath(False);
end;
