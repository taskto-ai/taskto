package main

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	trayWatcher     = "org.kde.StatusNotifierWatcher"
	trayWatcherPath = "/StatusNotifierWatcher"
	trayAskWait     = time.Second
)

func nameTray(icon *application.SystemTray) { icon.SetLabel("taskto") }

func trayShown() bool {
	bus, err := dbus.SessionBus()
	return err == nil && trayHostOn(bus)
}

func trayHostOn(bus *dbus.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), trayAskWait)
	defer cancel()
	var shown dbus.Variant
	err := bus.Object(trayWatcher, trayWatcherPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, trayWatcher, "IsStatusNotifierHostRegistered").Store(&shown)
	registered, isBool := shown.Value().(bool)
	return err == nil && isBool && registered
}

func setTrayIcon(icon *application.SystemTray, state trayState) {
	defer func() { _ = recover() }()
	icon.SetIcon(trayPicture("icon", state))
}
