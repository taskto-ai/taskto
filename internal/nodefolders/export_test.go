package nodefolders

import "os"

func SetLinkFile(replace func(root *os.Root, from, to string) error) func() {
	previous := linkFile
	linkFile = replace
	return func() { linkFile = previous }
}
