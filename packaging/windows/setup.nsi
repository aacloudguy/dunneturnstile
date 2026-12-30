; The Windows download: asks one question, then lets install.ps1 do the work, so that there is one set of
; install rules. Without a window: setup.exe /S [/LAN | /NOLAN]. Without either, an update keeps what is set.
; The log of the last install is in %TEMP%\DunneTurnstile-setup.log.
Unicode true
!include LogicLib.nsh
!include nsDialogs.nsh
!include FileFunc.nsh
!include x64.nsh
!include WinVer.nsh

Name "DunneTurnstile"
OutFile "${OUT}"
RequestExecutionLevel admin
InstallDir "$PROGRAMFILES64\DunneTurnstile"
SetCompressor /SOLID lzma
BrandingText "DunneTurnstile ${VERSION}, by Dunne, Corp."
ShowInstDetails hide
ShowUninstDetails hide
VIProductVersion "${VERSION}.0"
VIAddVersionKey ProductName "DunneTurnstile"
VIAddVersionKey CompanyName "Dunne, Corp."
VIAddVersionKey FileDescription "DunneTurnstile setup"
VIAddVersionKey FileVersion "${VERSION}"
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey LegalCopyright "Dunne, Corp. MIT licence"

!define ENTRY "Software\Microsoft\Windows\CurrentVersion\Uninstall\DunneTurnstile"
; This is a 32-bit program: without Sysnative it would get the 32-bit PowerShell, with other folders.
!define PS '"$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -File'

Var Now    ; who may ask for turns now: 10 nobody else, 11 the home network, 12 chosen computers
Var Choice ; -Lan, -NoLan or -Keep
Var Yes
Var No
Var KeepIt

Page custom Ask Answered
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles

Function .onInit
  ${IfNot} ${RunningX64}
  ${OrIfNot} ${AtLeastWin10}
    MessageBox MB_OK|MB_ICONSTOP "DunneTurnstile needs 64-bit Windows 10 or newer." /SD IDOK
    SetErrorLevel 2
    Abort
  ${EndIf}
  SetRegView 64
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File "/oname=state.ps1" "${FILES}\install.ps1"
  nsExec::Exec '${PS} "$PLUGINSDIR\state.ps1" -State'
  Pop $Now
  StrCpy $Choice "-Keep"
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "/LAN" $1
  ${IfNot} ${Errors}
    StrCpy $Choice "-Lan"
  ${EndIf}
  ClearErrors
  ${GetOptions} $0 "/NOLAN" $1
  ${IfNot} ${Errors}
    StrCpy $Choice "-NoLan"
  ${EndIf}
FunctionEnd

Function Ask
  nsDialogs::Create 1018
  Pop $0
  ${NSD_CreateLabel} 0 0 100% 24u "DunneTurnstile lets programs take turns with this computer's cores, memory and graphics card."
  Pop $0
  ${NSD_CreateLabel} 0 32u 100% 20u "May other devices on your home network take turns here, such as an iPad?"
  Pop $0
  ${NSD_CreateRadioButton} 0 56u 100% 12u "&No, only this computer"
  Pop $No
  ${NSD_CreateRadioButton} 0 72u 100% 12u "&Yes. Each device needs a code from this computer once"
  Pop $Yes
  ${If} $Now == 12
    ${NSD_CreateRadioButton} 0 88u 100% 12u "&Keep the computers that you chose before"
    Pop $KeepIt
    ${NSD_Check} $KeepIt
  ${ElseIf} $Now == 11
  ${OrIf} $Choice == "-Lan"
    ${NSD_Check} $Yes
  ${Else}
    ${NSD_Check} $No
  ${EndIf}
  GetDlgItem $0 $HWNDPARENT 1
  SendMessage $0 ${WM_SETTEXT} 0 "STR:&Install"
  nsDialogs::Show
FunctionEnd

Function Answered
  StrCpy $Choice "-NoLan"
  ${NSD_GetState} $Yes $0
  ${If} $0 == ${BST_CHECKED}
    StrCpy $Choice "-Lan"
  ${EndIf}
  ${If} $Now == 12
    ${NSD_GetState} $KeepIt $0
    ${If} $0 == ${BST_CHECKED}
      StrCpy $Choice "-Keep"
    ${EndIf}
  ${EndIf}
FunctionEnd

Section
  SetRegView 64
  SetOutPath "$PLUGINSDIR\files"
  File "${FILES}\*.*"
  StrCpy $2 "-Open"
  ${If} ${Silent}
    StrCpy $2 ""
  ${EndIf}
  DetailPrint "Installing..."
  ; cmd is a 64-bit program here, which has no Sysnative: its System32 is the real one.
  nsExec::ExecToStack '"$WINDIR\Sysnative\cmd.exe" /c ""$WINDIR\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\files\install.ps1" $Choice $2 > "$TEMP\DunneTurnstile-setup.log" 2>&1"'
  Pop $0
  Pop $1
  ${If} $0 != 0
    MessageBox MB_OK|MB_ICONSTOP "DunneTurnstile could not be installed. If it was here before, that version goes on working.$\r$\n$\r$\nWhat went wrong is in $TEMP\DunneTurnstile-setup.log" /SD IDOK
    SetErrorLevel 1
    Quit ; Abort would leave a window with nothing but Cancel
  ${EndIf}
  SetOutPath "$INSTDIR"
  File "${FILES}\install.ps1"
  File "${FILES}\LICENSE"
  File "${FILES}\THIRD_PARTY_NOTICES.md"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  WriteRegStr HKLM "${ENTRY}" DisplayName "DunneTurnstile"
  WriteRegStr HKLM "${ENTRY}" DisplayVersion "${VERSION}"
  WriteRegStr HKLM "${ENTRY}" Publisher "Dunne, Corp."
  WriteRegStr HKLM "${ENTRY}" DisplayIcon "$INSTDIR\dunneturnstile-tray.exe"
  WriteRegStr HKLM "${ENTRY}" URLInfoAbout "https://github.com/aacloudguy/dunneturnstile"
  WriteRegStr HKLM "${ENTRY}" UninstallString '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${ENTRY}" QuietUninstallString '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${ENTRY}" NoModify 1
  WriteRegDWORD HKLM "${ENTRY}" NoRepair 1
  DetailPrint "Installed. Your browser shows the status page."
SectionEnd

Section Uninstall
  SetRegView 64
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  CopyFiles /SILENT "$INSTDIR\install.ps1" "$PLUGINSDIR\install.ps1"
  nsExec::ExecToLog '${PS} "$PLUGINSDIR\install.ps1" -Uninstall'
  Pop $0
  ${If} $0 != 0
    MessageBox MB_OK|MB_ICONSTOP "DunneTurnstile could not be removed completely. Restart the computer and try again." /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  DeleteRegKey HKLM "${ENTRY}"
  DetailPrint "Removed. Your settings are still in the folder ProgramData\DunneTurnstile."
SectionEnd
