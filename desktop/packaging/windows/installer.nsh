; What agentyard adds to MyGo's Windows installer (mygo.json's
; windows.installerInclude; MyGo's docs/distribution.md has the hooks).
; Per user, with no admin: %LOCALAPPDATA%\Programs\agentyard\app, where the
; Wails app was, which it replaces. The daemon, agents' hooks and people's
; PATH name agentyard.exe there.
!include "LogicLib.nsh"
!include "FileFunc.nsh"
!include "WinMessages.nsh"
!include "nsDialogs.nsh"

; Now: in a macro it is the folder of the script that inserts it.
!define HERE "${__FILEDIR__}"
!define OWN "$LOCALAPPDATA\Programs\agentyard"
!define WAILS "Software\Microsoft\Windows\CurrentVersion\Uninstall\agentyard"
!define ENTRY "Software\Microsoft\Windows\CurrentVersion\Uninstall\dev.agentyard.app"
!define PS '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File'

Var purge     ; the uninstaller's: "--purge" when agentyard's data goes too
Var purgeBox
Var fresh     ; the installer's: "1" when no agentyard is installed

!macro customInit
  ; MyGo's own default is one folder up. /D= and an installed one's stay.
  ${If} $INSTDIR == "$LOCALAPPDATA\Programs\app"
    StrCpy $INSTDIR "${OWN}\app"
  ${EndIf}
!macroend

; path runs path.ps1 (add or del) on the user's own PATH, then tells running
; programs that the environment changed.
!macro path mode
  InitPluginsDir
  File "/oname=$PLUGINSDIR\path.ps1" "${HERE}/path.ps1"
  nsExec::ExecToLog '${PS} "$PLUGINSDIR\path.ps1" ${mode} "$INSTDIR"'
  Pop $0
  SendMessage ${HWND_BROADCAST} ${WM_SETTINGCHANGE} 0 "STR:Environment" /TIMEOUT=5000
!macroend

; In place of ending every program of the folder: agents run on.
!macro customCloseApp
  ; "app" is any folder's name: one with files that aren't the app's isn't
  ; ours to replace, nor to remove later.
  ${DirState} "$INSTDIR" $0
  ${If} $0 == 1
  ${AndIf} $INSTDIR != "${OWN}\app"
  ${AndIfNot} ${FileExists} "$INSTDIR\agentyard-gui.exe"
    StrCpy $INSTDIR "$INSTDIR\agentyard"
  ${EndIf}
  StrCpy $fresh "1"
  ReadRegStr $0 HKCU "${WAILS}" "InstallLocation"
  ReadRegStr $1 HKCU "${ENTRY}" "InstallLocation"
  ${If} "$0$1" != ""
    StrCpy $fresh ""
  ${EndIf}
  InitPluginsDir
  File "/oname=$PLUGINSDIR\close.ps1" "${HERE}/close.ps1"
  DetailPrint "Closing agentyard's window (its agents run on)..."
  nsExec::ExecToLog '${PS} "$PLUGINSDIR\close.ps1" "$INSTDIR"'
  Pop $0
  ${If} $0 != 0
    MessageBox MB_ICONSTOP|MB_OK "Some of agentyard's files are still in use. Quit agentyard, or restart Windows, and run the installer again." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
!macroend

!macro customInstall
  ; The Wails app's own uninstaller, its entry in Settings > Apps, what its
  ; updates left, and its window's WebView2 data.
  ReadRegStr $0 HKCU "${WAILS}" "InstallLocation"
  ${If} $0 != ""
    DeleteRegKey HKCU "${WAILS}"
    Delete "$0\uninstall.exe"
    FindFirst $1 $2 "$0\.app.*"
    ${DoWhile} $2 != ""
      RMDir /r "$0\$2"
      FindNext $1 $2
    ${Loop}
    FindClose $1
    RMDir /r "$APPDATA\agentyard-gui.exe"
  ${EndIf}
  WriteRegStr HKCU "${ENTRY}" "URLInfoAbout" "https://prashgu.pt/agentyard/"
  ; Only at first: someone who took it off their PATH meant it.
  ${If} $fresh == "1"
    !insertmacro path add
  ${EndIf}
!macroend

; The uninstaller's first page: agentyard's data stays unless it's ticked.
!macro customUnPage
  nsDialogs::Create 1018
  Pop $0
  ${NSD_CreateLabel} 0 0 100% 36u "agentyard's data stays on this computer: your agents' homes, the logins agentyard stored, its browser's sign-ins, its settings. Your projects are never touched."
  Pop $0
  ${NSD_CreateCheckBox} 0 44u 100% 12u "Also remove agentyard's data"
  Pop $purgeBox
  ${If} $purge != ""
    ${NSD_Check} $purgeBox
  ${EndIf}
  nsDialogs::Show
!macroend

!macro customUnPageLeave
  ${NSD_GetState} $purgeBox $0
  StrCpy $purge ""
  ${If} $0 == ${BST_CHECKED}
    StrCpy $purge "--purge"
  ${EndIf}
!macroend

; agentyard stops itself cleanly, without a window: the app, every agent
; with its VM or sandbox, the daemon and its own Rex server. Interactively it
; first lists the agents that run and asks; with /S it just stops them.
!macro customUnCloseApp
  ${If} ${FileExists} "$INSTDIR\agentyard.exe"
    ${IfNot} ${Silent}
      nsExec::ExecToStack '"$INSTDIR\agentyard.exe" guest uninstall --list'
      Pop $0
      Pop $1
      ${If} $0 == 0
      ${AndIf} $1 != ""
        StrCpy $2 "They stop, with their VMs and agentyard's daemon. Their state is kept."
        ${If} $purge != ""
          StrCpy $2 "They stop, with their VMs and agentyard's daemon, and agentyard's data is removed: their state, the logins it stored, its browser's sign-ins, settings."
        ${EndIf}
        ${If} ${Cmd} `MessageBox MB_ICONQUESTION|MB_OKCANCEL "These agents are running:$\r$\n$\r$\n$1$\r$\n$2" IDCANCEL`
          Abort
        ${EndIf}
      ${EndIf}
    ${EndIf}
    DetailPrint "Stopping agentyard (its app, agents and daemon)..."
    nsExec::ExecToLog '"$INSTDIR\agentyard.exe" guest uninstall $purge'
    Pop $0
  ${EndIf}
  ; What is left of the folder's own programs.
  Push "$INSTDIR"
  Call un.CloseApp
!macroend

!macro customUnInstall
  !insertmacro path del
  ${If} $purge != ""
    ; In case agentyard couldn't remove all of it. Only a folder that is an
    ; agentyard home: one with what guest uninstall --purge looks for.
    ReadEnvStr $0 AGENTYARD_HOME
    ${If} $0 == ""
      StrCpy $0 "$PROFILE\.agentyard"
    ${EndIf}
    ${If} ${FileExists} "$0\mesh.yaml"
    ${OrIf} ${FileExists} "$0\runtime\*.*"
    ${OrIf} ${FileExists} "$0\agentyardd.log"
      RMDir /r "$0"
    ${EndIf}
    ; The harnesses agentyard installed for unisolated agents.
    RMDir /r "$PROFILE\.local\share\agentyard"
  ${EndIf}
  ; The app's own state: its window, preferences, logs and WebView2 data.
  ; Unsaved text it kept in a crash stays, unless the data goes too: someone
  ; who installs agentyard again gets it back.
  RMDir /r "$LOCALAPPDATA\agentyard\WebView2"
  RMDir "$LOCALAPPDATA\agentyard"
  ${If} $purge != ""
  ${OrIfNot} ${FileExists} "$APPDATA\agentyard\recovery\*.json"
    RMDir /r "$APPDATA\agentyard"
  ${EndIf}
  SetOutPath "$TEMP"
  StrCpy $1 0
  ${Do} ; a virus scanner may hold a file for a moment
    RMDir /r "$INSTDIR"
    ${If} $INSTDIR == "${OWN}\app"
      RMDir /r "${OWN}"
    ${EndIf}
    ${IfNot} ${FileExists} "$INSTDIR\*.*"
      ${ExitDo}
    ${EndIf}
    Sleep 500
    IntOp $1 $1 + 1
  ${LoopUntil} $1 >= 20
  ${If} ${FileExists} "$INSTDIR\*.*"
    MessageBox MB_ICONEXCLAMATION|MB_OK "Another program has some of agentyard's files open. They are left in $INSTDIR, and you can delete that folder later." /SD IDOK
  ${EndIf}
!macroend
