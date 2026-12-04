//go:build !unix

package nodes

import "io/fs"

func ownedByThisUser(fs.FileInfo) bool { return false }
