package main

const pickerCancelledOnWindows = "cancelled by user"

func (d *desktop) chooseFolder() (string, error) {
	return pickedFolder(d.app.Dialog.OpenFile().
		CanChooseFiles(false).
		CanChooseDirectories(true).
		CanCreateDirectories(true).
		SetTitle(systemWords().say("choose_folder")).
		AttachToWindow(d.local).
		PromptForSingleSelection())
}

func pickedFolder(path string, err error) (string, error) {
	if err != nil && err.Error() == pickerCancelledOnWindows {
		return "", nil
	}
	return path, err
}
