//go:build !linux && !darwin && !windows

package nodefolders

import "os"

func renameNoReplace(*os.File, string, string) error { return errNoAtomicRename }
