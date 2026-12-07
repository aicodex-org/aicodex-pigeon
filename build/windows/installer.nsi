Unicode true
RequestExecutionLevel user
SetCompressor /SOLID lzma
AllowSkipFiles off

!include "MUI2.nsh"
!include "WinVer.nsh"
!include "x64.nsh"

!ifndef IsNativeARM64
  !error "Use NSIS 3.11 or newer with native architecture support."
!endif

!define PRODUCT_ID "com.leagsoft.pigeon"
!define APP_NAME "联软信鸽"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${PRODUCT_ID}"
!define APP_PATH_KEY "Software\Microsoft\Windows\CurrentVersion\App Paths\pigeon.exe"
!define SETUP_DIR "$LOCALAPPDATA\Programs\pigeon"

Name "aicodex-pigeon"
OutFile "aicodex-pigeon-setup.exe"
InstallDir "${SETUP_DIR}"
VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=1033 "ProductName" "aicodex-pigeon"
VIAddVersionKey /LANG=1033 "FileDescription" "aicodex-pigeon setup (${ARCH})"
VIAddVersionKey /LANG=1033 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=1033 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=1033 "CompanyName" "Leagsoft"
VIAddVersionKey /LANG=1033 "LegalCopyright" "Leagsoft. Includes code from yetone (MIT)."

!define MUI_ICON "icon-windows.ico"
!define MUI_UNICON "icon-windows.ico"
!define MUI_ABORTWARNING
!define MUI_WELCOMEPAGE_TEXT "$(Welcome)"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

LangString Welcome ${LANG_ENGLISH} "Setup installs aicodex-pigeon for your Windows account.$\r$\n$\r$\nQuit Pigeon before upgrading. The desktop window requires Microsoft Edge WebView2 Runtime. If it is missing, Pigeon provides the Microsoft download link when you first open it."
LangString Welcome ${LANG_SIMPCHINESE} "此向导为当前用户安装联软信鸽。$\r$\n$\r$\n升级前请退出联软信鸽。桌面窗口需要 Microsoft Edge WebView2 运行时，缺少时可通过首次启动提示打开微软下载页。"
LangString WrongWindows ${LANG_ENGLISH} "This setup requires Windows 10 or later on ${ARCH}."
LangString WrongWindows ${LANG_SIMPCHINESE} "此安装包仅支持 ${ARCH} 架构的 Windows 10 或更新版本。"
LangString Busy ${LANG_ENGLISH} "Another aicodex-pigeon setup or uninstall is running. Close it and try again."
LangString Busy ${LANG_SIMPCHINESE} "联软信鸽的另一个安装或卸载程序正在运行。请关闭后重试。"
LangString InstallFailed ${LANG_ENGLISH} "Pigeon could not be installed. Quit Pigeon and make sure the installation directory is writable, then try again."
LangString InstallFailed ${LANG_SIMPCHINESE} "无法安装联软信鸽。请退出联软信鸽，确认安装目录可写后重试。"
LangString RemoveFailed ${LANG_ENGLISH} "Pigeon could not be removed. Quit Pigeon and try again. If its executable is missing, reinstall Pigeon before removing it."
LangString RemoveFailed ${LANG_SIMPCHINESE} "无法卸载联软信鸽。请退出程序后重试。如果程序文件已丢失，请先重新安装。"
LangString Unowned ${LANG_ENGLISH} "This directory is no longer the registered aicodex-pigeon installation. Use Installed apps to uninstall the registered copy."
LangString Unowned ${LANG_SIMPCHINESE} "此目录不再是联软信鸽登记的安装位置。请从系统的已安装应用中卸载登记的版本。"

Var payload

!macro LockSetup
  ; Keeping the handle open holds the lock until this process exits.
  System::Call 'kernel32::CreateMutexW(p 0, i 0, w "Local\${PRODUCT_ID}.setup") p.r0 ?e'
  Pop $1
  ${If} $0 == 0
  ${OrIf} $1 == 183 ; ERROR_ALREADY_EXISTS
    MessageBox MB_ICONSTOP|MB_OK "$(Busy)" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
!macroend

Function .onInit
  !if "${ARCH}" == "amd64"
    ${IfNot} ${IsNativeAMD64}
      Goto unsupported
    ${EndIf}
  !else if "${ARCH}" == "arm64"
    ${IfNot} ${IsNativeARM64}
      Goto unsupported
    ${EndIf}
  !else
    !error "Unsupported payload architecture: ${ARCH}"
  !endif
  ${IfNot} ${AtLeastWin10}
    Goto unsupported
  ${EndIf}
  !insertmacro LockSetup
  SetShellVarContext current
  SetRegView 64
  StrCpy $INSTDIR "${SETUP_DIR}"
  Return
unsupported:
  MessageBox MB_ICONSTOP|MB_OK "$(WrongWindows)" /SD IDOK
  SetErrorLevel 1
  Abort
FunctionEnd

Section "aicodex-pigeon"
  SetOutPath "$INSTDIR"
  ClearErrors
  ; Stage the executable in its own folder before swapping it in. A locked
  ; destination leaves the previous executable in place.
  GetTempFileName $payload "$INSTDIR"
  IfErrors install_failed
  File /oname=$payload "pigeon.exe"
  IfErrors install_failed
  ; MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH
  System::Call 'kernel32::MoveFileExW(w "$payload", w "$INSTDIR\pigeon.exe", i 9) i.r0'
  ${If} $0 == 0
    Goto install_failed
  ${EndIf}
  StrCpy $payload ""
  File "LICENSE"
  File "THIRD_PARTY_NOTICES"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}.lnk" "$INSTDIR\pigeon.exe" "" "$INSTDIR\pigeon.exe"

  WriteRegStr HKCU "Software\pigeon" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${APP_PATH_KEY}" "" "$INSTDIR\pigeon.exe"
  WriteRegStr HKCU "${APP_PATH_KEY}" "Path" "$INSTDIR"
  WriteRegStr HKCU "Software\Classes\pigeon" "" "URL:Pigeon Protocol"
  WriteRegStr HKCU "Software\Classes\pigeon" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\pigeon\DefaultIcon" "" "$INSTDIR\pigeon.exe,0"
  WriteRegStr HKCU "Software\Classes\pigeon\shell\open\command" "" '"$INSTDIR\pigeon.exe" "%1"'

  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APP_NAME} (aicodex-pigeon)"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "Leagsoft"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\pigeon.exe,0"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "PigeonSetup" 1
  IfErrors install_failed
  Goto install_done
install_failed:
  ${If} $payload != ""
    Delete "$payload"
  ${EndIf}
  MessageBox MB_ICONSTOP|MB_OK "$(InstallFailed)" /SD IDOK
  SetErrorLevel 1
  Abort
install_done:
SectionEnd

Function un.onInit
  !insertmacro LockSetup
  SetShellVarContext current
  SetRegView 64
  ReadRegDWORD $0 HKCU "${UNINSTALL_KEY}" "PigeonSetup"
  ReadRegStr $1 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ${If} $0 != 1
  ${OrIf} $1 != $INSTDIR
    MessageBox MB_ICONSTOP|MB_OK "$(Unowned)" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
FunctionEnd

Section "Uninstall"
  ; Use Pigeon's normal cleanup to disconnect only its agents, stop its
  ; service, and unregister its shortcuts. Keep all user data for reinstall.
  ClearErrors
  ExecWait '"$INSTDIR\pigeon.exe" uninstall --yes --keep-data' $0
  IfErrors remove_failed
  ${If} $0 != 0
    Goto remove_failed
  ${EndIf}

  Delete "$INSTDIR\pigeon.exe"
  IfErrors remove_failed
  Delete "$INSTDIR\pigeon.com"
  Delete "$INSTDIR\LICENSE"
  Delete "$INSTDIR\THIRD_PARTY_NOTICES"
  Delete "$INSTDIR\Uninstall.exe"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
  RMDir "$INSTDIR"
  Goto remove_done
remove_failed:
  MessageBox MB_ICONSTOP|MB_OK "$(RemoveFailed)" /SD IDOK
  SetErrorLevel 1
  Abort
remove_done:
SectionEnd
