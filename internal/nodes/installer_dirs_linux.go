package nodes

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// PrepareInstallerMetadataDirectories is for the OS installer to call before
// invoking the metadata-only installer command on a fresh Linux host.
func PrepareInstallerMetadataDirectories() error {
	return prepareInstallerMetadataDirectoriesAt(filepath.Dir(supervisorMetadataPath))
}

func prepareInstallerMetadataDirectoriesAt(path string) error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return errors.New("installer requires root")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid metadata directory")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return errors.New("untrusted metadata directory")
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(e, unix.ENOENT) {
			if e = unix.Mkdirat(fd, part, 0755); e != nil && !errors.Is(e, unix.EEXIST) {
				return e
			}
			next, e = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if e != nil {
			return e
		}
		_ = unix.Close(fd)
		fd = next
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
		return errors.New("untrusted metadata directory")
	}
	return nil
}
