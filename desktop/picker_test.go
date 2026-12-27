package main

import (
	"errors"
	"testing"
)

func TestTheFolderPickerSharesNothingByItself(t *testing.T) {
	panel, ran := says(t, "")
	for _, c := range []struct {
		name, path, want string
		picker, failure  error
	}{
		{"a folder", "/home/ana/my reports", "/home/ana/my reports", nil, nil},
		{"closed", "", "", nil, nil},
		{"closed on Windows", "", "", errors.New(pickerCancelledOnWindows), nil},
		{"it did not open", "", "", errors.New("no display"), errPicker},
	} {
		panel.askFolder = func() (string, error) { return pickedFolder(c.path, c.picker) }
		if path, err := panel.ChooseFolder(); path != c.want || !errors.Is(err, c.failure) {
			t.Errorf("%s: %q %v", c.name, path, err)
		}
	}
	if ran() != "" {
		t.Errorf("choosing ran %q", ran())
	}
}
