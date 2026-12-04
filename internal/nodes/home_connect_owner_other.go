//go:build !unix

package nodes

import (
	"io/fs"
	"os"
)

const homeConnectionOpenFlags = os.O_RDONLY

func ownedByThisUser(fs.FileInfo) bool { return false }
