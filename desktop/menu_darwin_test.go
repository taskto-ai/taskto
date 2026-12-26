package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestTheMacMenusQuitIsNotTheSystemsOwn(t *testing.T) {
	application.New(application.Options{Name: "taskto"})
	menu := application.DefaultApplicationMenu()
	if menu.FindByRole(application.Quit) == nil {
		t.Fatal("the toolkit's menu has no Quit: this test proves nothing")
	}
	checkQuitItem(t, menu)
}
