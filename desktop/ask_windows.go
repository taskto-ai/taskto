package main

import "golang.org/x/sys/windows"

const answerYes = 6

func askPerson(title, text, _, _ string) bool {
	question, err := windows.UTF16PtrFromString(title + "\n\n" + text)
	if err != nil {
		return false
	}
	answer, err := windows.MessageBox(0, question, windows.StringToUTF16Ptr("taskto"), windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION|windows.MB_SETFOREGROUND)
	return err == nil && answer == answerYes
}
