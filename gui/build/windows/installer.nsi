; agentyard's Windows installer, made by scripts/release-installer.sh:
;   makensis -DVERSION=0.3.2 -DNUMVERSION=0.3.2 -DSRC=<install root>
;            -DICON=<icon.ico> -DPATHPS=<path.ps1> -DOUT=<setup.exe>
; Per user, with no admin: %LOCALAPPDATA%\Programs\agentyard holds the
; uninstaller and app\, the release's install root (the zip's agentyard\),
; which the self-updater replaces as a whole. A Start menu entry, an entry
; in Settings > Apps (HKCU), and, if ticked, app\ on the user's PATH for
; the agentyard command.
Unicode true
ManifestDPIAware true
RequestExecutionLevel user
SetCompressor /SOLID lzma

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"
!include "WinMessages.nsh"
!include "Sections.nsh"

!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\agentyard"

Name "agentyard"
OutFile "${OUT}"
; Always here: the uninstaller removes this folder whole, so it's never
; one the user picked that holds anything else.
InstallDir "$LOCALAPPDATA\Programs\agentyard"
BrandingText "agentyard ${VERSION}"

VIProductVersion "${NUMVERSION}.0"
VIAddVersionKey "ProductName" "agentyard"
VIAddVersionKey "CompanyName" "agentyard"
VIAddVersionKey "FileDescription" "agentyard installer"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${NUMVERSION}"
VIAddVersionKey "LegalCopyright" "Copyright (c) Prashant Gupta. MIT licence."

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC
!define MUI_FINISHPAGE_RUN "$INSTDIR\app\agentyard-gui.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open agentyard"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_COMPONENTS
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; path runs path.ps1 (add or del) on the user's own PATH for app\, then
; tells running programs the environment changed.
!macro path mode
  InitPluginsDir
  File "/oname=$PLUGINSDIR\path.ps1" "${PATHPS}"
  nsExec::ExecToLog '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\path.ps1" ${mode} "$INSTDIR\app"'
  Pop $0
  SendMessage ${HWND_BROADCAST} ${WM_SETTINGCHANGE} 0 "STR:Environment" /TIMEOUT=5000
!macroend

; stop asks the installed agentyard to stop cleanly, without a window:
; the app, every agent with its VM or sandbox, the daemon, and agentyard's
; own Rex server (never one it didn't start), then what's left of this
; install's own processes (agentyard guest uninstall). Their state is
; kept unless $R0 adds --purge. Interactively it first lists the agents
; that run and asks; with /S it just stops them. A running program's
; files can't be replaced or removed.
!macro stop un
Function ${un}stop
  ${IfNot} ${FileExists} "$INSTDIR\app\agentyard.exe"
    Return
  ${EndIf}
  ${IfNot} ${Silent}
    nsExec::ExecToStack '"$INSTDIR\app\agentyard.exe" guest uninstall --list'
    Pop $0
    Pop $1
    ${If} $0 == 0
    ${AndIf} $1 != ""
      ${If} $R0 == "--purge"
        StrCpy $2 "They stop, with their VMs and agentyard's daemon, and agentyard's data is removed: their state, the logins it stored, settings."
      ${Else}
        StrCpy $2 "They stop, with their VMs and agentyard's daemon, so its files can be changed. Their state is kept."
      ${EndIf}
      MessageBox MB_ICONQUESTION|MB_OKCANCEL "These agents are running:$\r$\n$\r$\n$1$\r$\n$2" IDOK +2
        Abort
    ${EndIf}
  ${EndIf}
  DetailPrint "Stopping agentyard (its app, agents and daemon)..."
  nsExec::ExecToLog '"$INSTDIR\app\agentyard.exe" guest uninstall $R0'
  Pop $0
  ${If} $0 == 2
    ; An agentyard from before guest uninstall: down stops its agents
    ; and daemon.
    nsExec::ExecToLog '"$INSTDIR\app\agentyard.exe" down'
    Pop $0
  ${EndIf}
FunctionEnd
!macroend
!insertmacro stop ""
!insertmacro stop "un."

Section "agentyard" SecApp
  SectionIn RO
  ; A new version replaces app\ whole, as the self-updater does; files of a
  ; running agentyard can't be replaced, so it's stopped first.
  StrCpy $R0 ""
  Call stop
  RMDir /r "$INSTDIR\app"
  ${If} ${FileExists} "$INSTDIR\app\*.*"
    MessageBox MB_ICONSTOP|MB_OK "Some of agentyard's files are still in use. Quit agentyard (and anything it started), or restart Windows, and run the installer again." /SD IDOK
    Abort
  ${EndIf}
  SetOutPath "$INSTDIR\app"
  File /r "${SRC}\*"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  CreateShortcut "$SMPROGRAMS\agentyard.lnk" "$INSTDIR\app\agentyard-gui.exe" "" "$INSTDIR\app\agentyard-gui.exe" 0
  WriteRegStr HKCU "${UNINST}" "DisplayName" "agentyard"
  WriteRegStr HKCU "${UNINST}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST}" "Publisher" "Prashant Gupta"
  WriteRegStr HKCU "${UNINST}" "URLInfoAbout" "https://prashgu.pt/agentyard/"
  WriteRegStr HKCU "${UNINST}" "DisplayIcon" "$INSTDIR\app\agentyard-gui.exe"
  WriteRegStr HKCU "${UNINST}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINST}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINST}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKCU "${UNINST}" "EstimatedSize" $0
SectionEnd

Section "Add the agentyard command to PATH" SecPath
  !insertmacro path add
SectionEnd

Section "un.agentyard" SecUnApp
  SectionIn RO
  Call un.stopFirst
  !insertmacro path del
  Delete "$SMPROGRAMS\agentyard.lnk"
  DeleteRegKey HKCU "${UNINST}"
  ; The app, the uninstaller, and what updates left beside the app
  ; (.app.old-*, .app.new-*): all agentyard's own folder. Your agents'
  ; homes (%USERPROFILE%\.agentyard) stay.
  ${GetFileName} "$INSTDIR" $0
  ${If} $0 == "agentyard"
    RMDir /r "$INSTDIR"
  ${EndIf}
  ; The window's WebView2 data (its cache and web storage: the app's
  ; layout and such), which WebView2 names after the app's executable.
  RMDir /r "$APPDATA\agentyard-gui.exe"
SectionEnd

; Unticked: your agents' homes stay unless you ask. (The label is short
; enough to fit the components list: its state, logins and settings.)
Section /o "un.Also remove agentyard's data: agents, logins, settings" SecData
  ; agentyard guest uninstall --purge removed it; this is in case it
  ; couldn't run, or couldn't remove all of it. Only a folder that is an
  ; agentyard home: one with what purgeHome looks for.
  ReadEnvStr $0 AGENTYARD_HOME
  ${If} $0 == ""
    StrCpy $0 "$PROFILE\.agentyard"
  ${EndIf}
  ${If} ${FileExists} "$0\mesh.yaml"
  ${OrIf} ${FileExists} "$0\runtime\*.*"
  ${OrIf} ${FileExists} "$0\agentyardd.log"
    RMDir /r "$0"
  ${EndIf}
  ; The harnesses agentyard installed for unisolated agents (pi, Codex,
  ; and the rest): agentyard's own folder, under any home's agents.
  RMDir /r "$PROFILE\.local\share\agentyard"
SectionEnd

; stopFirst stops agentyard before its files go, with --purge when its
; data goes too (after SecData, which it reads).
Function un.stopFirst
  StrCpy $R0 ""
  ${If} ${SectionIsSelected} ${SecData}
    StrCpy $R0 "--purge"
  ${EndIf}
  Call un.stop
FunctionEnd
