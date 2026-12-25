package main

import "github.com/wailsapp/wails/v3/pkg/application"

func askPerson(title, text, yes, no string) bool {
	agreed := false
	dialog := application.Get().Dialog.Question().SetTitle(title).SetMessage(text)
	dialog.AddButton(yes).OnClick(func() { agreed = true })
	dialog.AddButton(no).SetAsDefault().SetAsCancel()
	dialog.Show()
	return agreed
}
