package main

import (
	_ "embed"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed tray/template.png
var trayIcon []byte

func setTrayIcon(tray *application.SystemTray) { tray.SetTemplateIcon(trayIcon) }
