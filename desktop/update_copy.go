//go:build linux || windows

package main

import "os"

func copyOfSelf(folder updateFolder) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if self == folder.helper() {
		return self, nil
	}
	if err := os.MkdirAll(string(folder), 0o700); err != nil {
		return "", err
	}
	return folder.helper(), copyFile(self, folder.helper(), 0o700)
}
