package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func checkQuitItem(t *testing.T, menu *application.Menu) {
	t.Helper()
	askInMenu(menu, "Quit it", func() {})
	if menu.FindByRole(application.Quit) != nil {
		t.Fatal("a Quit item still has the role the system answers without a question")
	}
	if item := menu.FindByLabel("Quit it"); item == nil || item.GetAccelerator() == "" {
		t.Fatal("there is no Quit item with a shortcut")
	}
}

func TestTheAppMenusQuitIsNotTheSystemsOwn(t *testing.T) {
	menu := application.NewMenu()
	menu.AddSubmenu("taskto").Add("Quit").SetRole(application.Quit)
	checkQuitItem(t, menu)
}
