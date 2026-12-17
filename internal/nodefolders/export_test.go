package nodefolders

import "os"

func SetLinkFile(replace func(root *os.Root, from, to string) error) func() {
	previous := linkFile
	linkFile = replace
	return func() { linkFile = previous }
}

var ErrNoAtomicRename = errNoAtomicRename

func SetRenameNew(replace func(dir *os.File, from, to string) error) func() {
	previous := renameNew
	renameNew = replace
	return func() { renameNew = previous }
}

func SetAdmitPause(pause func()) func() {
	previous := admitPause
	admitPause = pause
	return func() { admitPause = previous }
}
