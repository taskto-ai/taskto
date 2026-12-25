package main

import "github.com/wailsapp/wails/v3/pkg/application"

func nameTray(*application.SystemTray) {}

func trayShown() bool { return true }

func setTrayIcon(icon *application.SystemTray, state trayState) {
	picture := trayPicture("icon", state)
	icon.SetIcon(picture).SetDarkModeIcon(picture)
}
