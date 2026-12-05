; LemuniDrive Windows 安装程序（Inno Setup 6.3 或更新，docs/desktop.md §5、§10）。
; 按用户安装、不需要管理员（装到 %LOCALAPPDATA%\Programs\LemuniDrive），开始菜单快捷方式、可选桌面快捷方式与登录时打开；
; 内置两个运行库的引导安装：
;   - Microsoft Edge WebView2 运行库（内嵌官方登录页需要；Windows 11 自带，没有时静默按用户安装，不需要管理员）；
;   - WinFsp（虚拟盘需要，安装需要管理员：勾选后弹出 UAC，不勾选不影响其他功能，挂载时可改用 WebDAV）。
; 安装 / 升级 / 卸载前先停止正在运行的后台服务（lemuni-drive-core stop），升级后由界面重新拉起；
; 卸载时注销资源管理器里的同步根与右键菜单（LemuniDrive.exe 登记的 HKCU 键），并询问是否删除数据目录（默认不删）。
;
; 由 scripts/build-windows.sh --installer 调用：
;   ISCC /DAppVersion=0.2.0 /DAppVersionNum=0.2.0 /DArch=x64|arm64 /DSourceDir=<组装好的程序目录> /DOutputDir=<输出目录>
;        [/DWebView2Setup=<MicrosoftEdgeWebview2Setup.exe>] [/DWinFspMsi=<winfsp-*.msi>] LemuniDrive.iss
; 客户端在线升级时静默运行：LemuniDrive-<版本>-windows-<架构>-setup.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /CLOSEAPPLICATIONS

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef AppVersionNum
  #define AppVersionNum AppVersion
#endif
#ifndef Arch
  #define Arch "x64"
#endif
#ifndef SourceDir
  #define SourceDir "..\dist\LemuniDrive-" + AppVersion + "-windows-" + Arch
#endif
#ifndef OutputDir
  #define OutputDir "..\dist"
#endif
#if Arch != "x64" && Arch != "arm64"
  #error Arch 只能是 x64 或 arm64
#endif
#define HasChinese FileExists(AddBackslash(CompilerPath) + "Languages\ChineseSimplified.isl")
#ifdef WebView2Setup
  #define HasWebView2 FileExists(WebView2Setup)
#else
  #define HasWebView2 0
#endif
#ifdef WinFspMsi
  #define HasWinFsp FileExists(WinFspMsi)
#else
  #define HasWinFsp 0
#endif

[Setup]
; 安装包与卸载程序用固定证书签名（build-windows.sh 有证书时传 /DSignTool=lemuni 与 /Slemuni=…，见 scripts/win-sign.ps1）
#ifdef SignTool
SignTool={#SignTool}
SignedUninstaller=yes
#endif
AppId={{3B8D0C6E-5F27-4C1B-9E44-6A1D2F7B9C51}
AppName=LemuniDrive
AppVersion={#AppVersion}
AppVerName=LemuniDrive {#AppVersion}
AppPublisher=LemonIT.CN
AppPublisherURL=https://github.com/LemonITCN/lemuni-drive
AppSupportURL=https://github.com/LemonITCN/lemuni-drive/issues
AppUpdatesURL=https://github.com/LemonITCN/lemuni-drive/releases
AppCopyright=Copyright (C) 2026 LemonIT.CN
VersionInfoVersion={#AppVersionNum}
VersionInfoProductVersion={#AppVersionNum}
VersionInfoDescription=LemuniDrive Setup
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
DefaultDirName={autopf}\LemuniDrive
DefaultGroupName=LemuniDrive
DisableProgramGroupPage=yes
DisableDirPage=auto
DisableReadyPage=yes
UsePreviousAppDir=yes
#if Arch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#else
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#endif
; Windows 10 1709（16299）起：Cloud Files 同步根需要它
MinVersion=10.0.16299
OutputDir={#OutputDir}
OutputBaseFilename=LemuniDrive-{#AppVersion}-windows-{#Arch}-setup
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
ShowLanguageDialog=auto
UninstallDisplayName=LemuniDrive
UninstallDisplayIcon={app}\LemuniDrive.exe
CloseApplications=yes
RestartApplications=no
ChangesEnvironment=yes
SetupIconFile=..\LemuniDrive\Resources\LemuniDrive.ico

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
#if HasChinese
Name: "zh"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"
#endif

[CustomMessages]
en.DeleteData=Also delete LemuniDrive data on this computer?%n%n%1%n%nIt holds your storage settings (with encrypted credentials), mount caches, scheduled jobs, accounts and logs. This cannot be undone.
en.StillRunning=LemuniDrive is still running. Quit LemuniDrive (including from the notification area) and try again.
en.WinFsp=Install WinFsp (needed to mount storages as drive letters; asks for administrator permission)
en.WebView2=Installing the Microsoft Edge WebView2 Runtime…
en.Login=Open LemuniDrive when I sign in to Windows
en.Components=Additional components:
#if HasChinese
zh.DeleteData=同时删除这台电脑上的 LemuniDrive 数据吗？%n%n%1%n%n里面有存储配置（凭据已加密）、挂载缓存、定时任务、账号与日志，删除后无法恢复。
zh.StillRunning=LemuniDrive 还在运行。请先退出 LemuniDrive（包括通知区域里的图标），再重试。
zh.WinFsp=安装 WinFsp（把存储挂载成盘符需要；会请求管理员权限）
zh.WebView2=正在安装 Microsoft Edge WebView2 运行库…
zh.Login=登录 Windows 时打开 LemuniDrive
zh.Components=附加组件：
#endif

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked
Name: "login"; Description: "{cm:Login}"; GroupDescription: "{cm:AdditionalIcons}"
#if HasWinFsp
Name: "winfsp"; Description: "{cm:WinFsp}"; GroupDescription: "{cm:Components}"; Check: not WinFspInstalled
#endif

[Files]
Source: "{#SourceDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs
#if HasWebView2
Source: "{#WebView2Setup}"; DestDir: "{tmp}"; DestName: "MicrosoftEdgeWebview2Setup.exe"; Flags: deleteafterinstall; Check: not WebView2Installed
#endif
#if HasWinFsp
Source: "{#WinFspMsi}"; DestDir: "{tmp}"; DestName: "winfsp.msi"; Flags: deleteafterinstall; Tasks: winfsp
#endif

[Icons]
Name: "{autoprograms}\LemuniDrive"; Filename: "{app}\LemuniDrive.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\LemuniDrive"; Filename: "{app}\LemuniDrive.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Registry]
Root: HKA; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "LemuniDrive"; ValueData: """{app}\LemuniDrive.exe"" --background"; Tasks: login; Flags: uninsdeletevalue
; 界面运行时登记的资源管理器右键菜单（同步根外壳注册失败时的退路），卸载时一并删除
Root: HKCU; Subkey: "Software\Classes\*\shell\LemuniDrive.Pin"; Flags: uninsdeletekey dontcreatekey
Root: HKCU; Subkey: "Software\Classes\*\shell\LemuniDrive.Free"; Flags: uninsdeletekey dontcreatekey
Root: HKCU; Subkey: "Software\Classes\Directory\shell\LemuniDrive.Pin"; Flags: uninsdeletekey dontcreatekey
Root: HKCU; Subkey: "Software\Classes\Directory\shell\LemuniDrive.Free"; Flags: uninsdeletekey dontcreatekey

[Run]
#if HasWebView2
Filename: "{tmp}\MicrosoftEdgeWebview2Setup.exe"; Parameters: "/silent /install"; StatusMsg: "{cm:WebView2}"; Flags: waituntilterminated; Check: not WebView2Installed
#endif
#if HasWinFsp
Filename: "msiexec.exe"; Parameters: "/i ""{tmp}\winfsp.msi"" /qb"; Flags: shellexec runascurrentuser waituntilterminated; Verb: "runas"; Tasks: winfsp
#endif
Filename: "{app}\LemuniDrive.exe"; Description: "{cm:LaunchProgram,LemuniDrive}"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "{app}\LemuniDrive.exe"; Parameters: "--unregister-shell"; Flags: runhidden waituntilterminated; RunOnceId: "UnregisterShell"
Filename: "{app}\lemuni-drive-core.exe"; Parameters: "stop"; Flags: runhidden waituntilterminated; RunOnceId: "StopDaemon"

[Code]
// WebView2 运行库是否已安装（机器级或用户级；pv 为版本号，非空且不是 0.0.0.0）
function WebView2Installed(): Boolean;
var
  V: String;
begin
  Result := False;
  if RegQueryStringValue(HKLM, 'SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'pv', V) and (V <> '') and (V <> '0.0.0.0') then
    Result := True
  else if RegQueryStringValue(HKLM, 'SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'pv', V) and (V <> '') and (V <> '0.0.0.0') then
    Result := True
  else if RegQueryStringValue(HKCU, 'Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'pv', V) and (V <> '') and (V <> '0.0.0.0') then
    Result := True;
end;

function WinFspInstalled(): Boolean;
var
  D: String;
begin
  Result := RegQueryStringValue(HKLM, 'SOFTWARE\WOW6432Node\WinFsp', 'InstallDir', D) or RegQueryStringValue(HKLM, 'SOFTWARE\WinFsp', 'InstallDir', D);
end;

// 升级前停掉正在运行的后台服务（否则 lemuni-drive-core.exe 被占用替换不了）；界面由 CloseApplications 关闭
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
  Core: String;
begin
  Result := '';
  Core := ExpandConstant('{app}\lemuni-drive-core.exe');
  if FileExists(Core) then
    Exec(Core, 'stop', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

// 界面运行期间持有命名互斥量 Local\LemuniDrive-UI；卸载前检查
function InitializeUninstall(): Boolean;
begin
  Result := True;
  if CheckForMutexes('Local\LemuniDrive-UI') then
  begin
    if not UninstallSilent then
      MsgBox(CustomMessage('StillRunning'), mbError, MB_OK);
    Result := False;
  end;
end;

// 数据目录默认保留；询问后才删，默认按钮是「否」
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep <> usPostUninstall then
    Exit;
  DataDir := ExpandConstant('{localappdata}\LemuniDrive');
  if (not UninstallSilent) and DirExists(DataDir) then
    if MsgBox(FmtMessage(CustomMessage('DeleteData'), [DataDir]), mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then
      DelTree(DataDir, True, True, True);
end;
