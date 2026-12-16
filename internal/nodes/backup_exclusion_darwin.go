package nodes

import (
	"bytes"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

const (
	backupExclusionAttribute = "com.apple.metadata:com_apple_backup_excludeItem"
	backupExclusionOwner     = "com.apple.backupd"
	spotlightMarkerName      = ".metadata_never_index"
)

var errBackupExclusion = errors.New("the credential's directory is not kept out of Time Machine and Spotlight")

func backupExclusionValue() []byte {
	return []byte("bplist00\x5f\x10\x11" + backupExclusionOwner + "\x08" +
		"\x00\x00\x00\x00\x00\x00\x01\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x1c")
}

func excludeFromBackupAndIndex(dir int) error {
	if err := unix.Fsetxattr(dir, backupExclusionAttribute, backupExclusionValue(), 0); err != nil {
		return fmt.Errorf("keep the directory out of Time Machine: %w", err)
	}
	fd, err := unix.Openat(dir, spotlightMarkerName, unix.O_WRONLY|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return fmt.Errorf("keep the directory out of Spotlight: %w", err)
	}
	return unix.Close(fd)
}

func checkBackupAndIndexExclusion(dir int) error {
	value := make([]byte, 256)
	n, err := unix.Fgetxattr(dir, backupExclusionAttribute, value)
	if err != nil || !bytes.Equal(value[:n], backupExclusionValue()) {
		return errBackupExclusion
	}
	var st unix.Stat_t
	if err = unix.Fstatat(dir, spotlightMarkerName, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errBackupExclusion
	}
	return nil
}
