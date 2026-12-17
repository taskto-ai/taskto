package nodefolders

import "os"

func SetResolveHeld(replace func(dir *os.File) (string, error)) func() {
	previous := resolveHeld
	resolveHeld = replace
	return func() { resolveHeld = previous }
}
