package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	trayWatcher     = "org.kde.StatusNotifierWatcher"
	trayWatcherPath = "/StatusNotifierWatcher"
	trayItem        = "org.kde.StatusNotifierItem"
	trayItemPath    = "/StatusNotifierItem"
	trayAskWait     = time.Second
)

func nameTray(icon *application.SystemTray) { icon.SetLabel("taskto") }

func trayShown() bool {
	bus, err := dbus.SessionBus()
	return err == nil && trayShownOn(bus, fmt.Sprintf("%s-%d-1", trayItem, os.Getpid()))
}

func trayShownOn(bus *dbus.Conn, item string) bool {
	registered, isBool := trayProperty(bus, trayWatcher, trayWatcherPath, trayWatcher, "IsStatusNotifierHostRegistered").(bool)
	return isBool && registered && trayProperty(bus, item, trayItemPath, trayItem, "Id") != nil
}

func trayProperty(bus *dbus.Conn, owner string, path dbus.ObjectPath, kind, name string) any {
	ctx, cancel := context.WithTimeout(context.Background(), trayAskWait)
	defer cancel()
	var value dbus.Variant
	if bus.Object(owner, path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, kind, name).Store(&value) != nil {
		return nil
	}
	return value.Value()
}

func setTrayIcon(icon *application.SystemTray, state trayState) {
	icon.SetIcon(trayPicture("icon", state))
}
