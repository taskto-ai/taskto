//go:build !unix

package browser

import "os"

func ownerOf(os.FileInfo) (uint32, bool) { return 0, false }

func fileID(os.FileInfo) string { return "" }
