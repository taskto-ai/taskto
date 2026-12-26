; The per-user installer of the desktop app: it asks for no administrator rights, writes only to the
; person's own folders and registry, and its uninstaller removes exactly what it put there. The
; pairing, the settings and the web session are elsewhere and are never touched.

Unicode true
SetCompressor /SOLID lzma
RequestExecutionLevel user
ManifestDPIAware true

!include MUI2.nsh
!include LogicLib.nsh
!include WinVer.nsh
!include x64.nsh
!include FileFunc.nsh

!define APP "$LOCALAPPDATA\Programs\taskto-desktop"
!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.taskto.desktop"
!define SCHEME "Software\Classes\taskto"
!define WEBVIEW "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
!define WEBVIEW_PAGE "https://developer.microsoft.com/microsoft-edge/webview2/"

Name "taskto (preview)"
OutFile "${OUTPUT}"
BrandingText "taskto ${VERSION}"
VIProductVersion "0.0.0.${RUN}"
VIAddVersionKey ProductName "taskto (preview)"
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey FileVersion "0.0.0.${RUN}"
VIAddVersionKey FileDescription "taskto (preview) installer"
VIAddVersionKey CompanyName "taskto"
VIAddVersionKey LegalCopyright "MIT"

!define MUI_ICON "taskto.ico"
!define MUI_UNICON "taskto.ico"
!define MUI_WELCOMEPAGE_TEXT "$(Welcome)"
!define MUI_FINISHPAGE_RUN "$INSTDIR\taskto-desktop.exe"
!define MUI_UNCONFIRMPAGE_TEXT_TOP "$(Kept)"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "PortugueseBR"

LangString Welcome ${LANG_ENGLISH} "This installs a preview of taskto for your account only. It needs no administrator rights.$\r$\n$\r$\nVersion ${VERSION}"
LangString Welcome ${LANG_PORTUGUESEBR} "Isto instala uma prévia do taskto somente para a sua conta. Não precisa de direitos de administrador.$\r$\n$\r$\nVersão ${VERSION}"
LangString Kept ${LANG_ENGLISH} "This removes taskto from your account. This computer's pairing, its settings and your sign-in are kept."
LangString Kept ${LANG_PORTUGUESEBR} "Isto remove o taskto da sua conta. O pareamento deste computador, as configurações e o seu login são mantidos."
LangString Busy ${LANG_ENGLISH} "taskto is running, or a background job it started is. Closing its window only hides it: choose Quit in the menu of its icon beside the clock. Wait for its background jobs to end, or stop them in taskto before you quit. Then try again."
LangString Busy ${LANG_PORTUGUESEBR} "O taskto está em execução, ou uma tarefa em segundo plano iniciada por ele. Fechar a janela só a esconde: escolha Sair no menu do ícone ao lado do relógio. Espere as tarefas em segundo plano terminarem, ou pare-as no taskto antes de sair. Depois tente de novo."
LangString WrongSystem ${LANG_ENGLISH} "This installer is for ${ARCH} computers with Windows 10 or later. Take the other one from the same place."
LangString WrongSystem ${LANG_PORTUGUESEBR} "Este instalador é para computadores ${ARCH} com Windows 10 ou mais recente. Use o outro, do mesmo lugar."
LangString NoWebView ${LANG_ENGLISH} "taskto is installed, but it needs Microsoft's WebView2 Runtime to show its windows, and this computer doesn't have it.$\r$\n$\r$\nOpen Microsoft's download page?"
LangString NoWebView ${LANG_PORTUGUESEBR} "O taskto foi instalado, mas precisa do WebView2 Runtime da Microsoft para mostrar as janelas, e este computador não o tem.$\r$\n$\r$\nAbrir a página de download da Microsoft?"

!macro WaitUntilQuit
	${Do}
		StrCpy $0 free
		${ForEach} $1 1 2 + 1
			StrCpy $2 "$INSTDIR\taskto-desktop.exe"
			${If} $1 = 2
				StrCpy $2 "$INSTDIR\taskto.exe"
			${EndIf}
			${If} ${FileExists} "$2"
				ClearErrors
				FileOpen $3 "$2" a
				${If} ${Errors}
					StrCpy $0 busy
				${Else}
					FileClose $3
				${EndIf}
			${EndIf}
		${Next}
		${If} $0 == busy
			MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(Busy)" /SD IDCANCEL IDRETRY +3
			SetErrorLevel 3
			Abort
		${EndIf}
	${LoopUntil} $0 == free
!macroend

Function .onInit
	StrCpy $INSTDIR "${APP}"
	StrCpy $0 no
	!if ${ARCH} == arm64
		${If} ${IsNativeARM64}
			StrCpy $0 yes
		${EndIf}
	!else
		${If} ${IsNativeAMD64}
			StrCpy $0 yes
		${EndIf}
	!endif
	${IfNot} ${AtLeastWin10}
		StrCpy $0 no
	${EndIf}
	${If} $0 == no
		MessageBox MB_OK|MB_ICONSTOP "$(WrongSystem)" /SD IDOK
		SetErrorLevel 4
		Quit
	${EndIf}
FunctionEnd

Function ExplainWebView
	ReadRegStr $0 HKLM "Software\${WEBVIEW}" pv
	${If} $0 == ""
	${OrIf} $0 == "0.0.0.0"
		ReadRegStr $0 HKCU "Software\${WEBVIEW}" pv
	${EndIf}
	${If} $0 == ""
	${OrIf} $0 == "0.0.0.0"
		DetailPrint "WebView2: ${WEBVIEW_PAGE}"
		MessageBox MB_YESNO|MB_ICONEXCLAMATION "$(NoWebView)" /SD IDNO IDNO +2
		ExecShell open "${WEBVIEW_PAGE}"
	${EndIf}
FunctionEnd

Section
	!insertmacro WaitUntilQuit
	SetOutPath "$INSTDIR"
	File "${FILES}\taskto-desktop.exe"
	File "${FILES}\taskto.exe"
	File "${FILES}\LICENSE.txt"
	WriteUninstaller "$INSTDIR\uninstall.exe"
	CreateDirectory "$SMPROGRAMS"
	CreateShortcut "$SMPROGRAMS\taskto.lnk" "$INSTDIR\taskto-desktop.exe"

	WriteRegStr HKCU "${SCHEME}" "" "URL:taskto"
	WriteRegStr HKCU "${SCHEME}" "URL Protocol" ""
	WriteRegStr HKCU "${SCHEME}\DefaultIcon" "" '"$INSTDIR\taskto-desktop.exe",0'
	WriteRegStr HKCU "${SCHEME}\shell\open\command" "" '"$INSTDIR\taskto-desktop.exe" -- "%1"'

	WriteRegStr HKCU "${UNINSTALL}" DisplayName "taskto (preview)"
	WriteRegStr HKCU "${UNINSTALL}" DisplayVersion "${VERSION}"
	WriteRegStr HKCU "${UNINSTALL}" DisplayIcon '"$INSTDIR\taskto-desktop.exe",0'
	WriteRegStr HKCU "${UNINSTALL}" Publisher "taskto"
	WriteRegStr HKCU "${UNINSTALL}" InstallLocation "$INSTDIR"
	WriteRegStr HKCU "${UNINSTALL}" UninstallString '"$INSTDIR\uninstall.exe"'
	WriteRegStr HKCU "${UNINSTALL}" QuietUninstallString '"$INSTDIR\uninstall.exe" /S'
	WriteRegDWORD HKCU "${UNINSTALL}" NoModify 1
	WriteRegDWORD HKCU "${UNINSTALL}" NoRepair 1
	${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
	WriteRegDWORD HKCU "${UNINSTALL}" EstimatedSize $0
	Call ExplainWebView
SectionEnd

Section Uninstall
	!insertmacro WaitUntilQuit
	Delete "$INSTDIR\taskto-desktop.exe"
	Delete "$INSTDIR\taskto.exe"
	Delete "$INSTDIR\LICENSE.txt"
	Delete "$INSTDIR\uninstall.exe"
	RMDir "$INSTDIR"
	Delete "$SMPROGRAMS\taskto.lnk"
	ReadRegStr $0 HKCU "${SCHEME}\shell\open\command" ""
	${If} $0 == '"$INSTDIR\taskto-desktop.exe" -- "%1"'
		DeleteRegKey HKCU "${SCHEME}"
	${EndIf}
	DeleteRegKey HKCU "${UNINSTALL}"
SectionEnd
