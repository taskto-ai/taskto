//go:build unix

package vault

import (
	"os"
	"path/filepath"
	"syscall"
)

func trustedProvider(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for name := path; ; name = filepath.Dir(name) {
		info, err := os.Lstat(name)
		if err != nil {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !trustedProviderPart(info.Mode(), st.Uid, name != path) {
			return false
		}
		if name == "/" {
			return true
		}
	}
}

func trustedProviderPart(mode os.FileMode, uid uint32, directory bool) bool {
	if uid != 0 || mode.Perm()&0022 != 0 {
		return false
	}
	if directory {
		return mode.IsDir()
	}
	return mode.IsRegular() && mode.Perm()&0111 != 0
}
