//go:build !windows

package nodejobs

import "os"

func replaceFile(from, to string) error { return os.Rename(from, to) }
