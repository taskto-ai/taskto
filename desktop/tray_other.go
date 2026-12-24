//go:build !darwin

package main

import (
	_ "embed"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed tray/icon.png
var trayIcon []byte

func setTrayIcon(tray *application.SystemTray) { tray.SetIcon(trayIcon).SetDarkModeIcon(trayIcon) }
