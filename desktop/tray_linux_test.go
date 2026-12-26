package main

import (
	"bufio"
	"os/exec"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

func testBus(t *testing.T) string {
	t.Helper()
	daemon := exec.CommandContext(t.Context(), "dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Start(); err != nil {
		t.Skip("no dbus-daemon here: ", err)
	}
	t.Cleanup(func() { _ = daemon.Process.Kill(); _ = daemon.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(address)
}

func joinBus(t *testing.T, address string) *dbus.Conn {
	t.Helper()
	bus, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	return bus
}

func TestATrayCountsOnlyWhereADesktopShowsIt(t *testing.T) {
	address := testBus(t)
	app, desktop := joinBus(t, address), joinBus(t, address)
	item := trayItem + "-1-1"
	if trayShownOn(app, item) {
		t.Fatal("a desktop with no tray was taken for one that has it")
	}
	props, err := prop.Export(desktop, trayWatcherPath, prop.Map{trayWatcher: {"IsStatusNotifierHostRegistered": {Value: false, Emit: prop.EmitFalse}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.RequestName(trayWatcher, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	if trayShownOn(app, item) {
		t.Fatal("a watcher that shows no icons was taken for a tray")
	}
	props.SetMust(trayWatcher, "IsStatusNotifierHostRegistered", true)
	if trayShownOn(app, item) {
		t.Fatal("a desktop that has no icon of this app was taken for its tray")
	}
	if _, err := prop.Export(app, trayItemPath, prop.Map{trayItem: {"Id": {Value: "taskto", Emit: prop.EmitFalse}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.RequestName(item, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	if !trayShownOn(app, item) {
		t.Fatal("the tray was not found")
	}
	if _, err := desktop.ReleaseName(trayWatcher); err != nil {
		t.Fatal(err)
	}
	if trayShownOn(app, item) {
		t.Fatal("a tray that is gone still counts")
	}
}
