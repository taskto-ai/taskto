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
)

var errBackupExclusion = errors.New("the credential's directory is not kept out of Time Machine")

func backupExclusionValue() []byte {
	return []byte("bplist00\x5f\x10\x11" + backupExclusionOwner + "\x08" +
		"\x00\x00\x00\x00\x00\x00\x01\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x1c")
}

func excludeFromBackup(dir int) error {
	if err := unix.Fsetxattr(dir, backupExclusionAttribute, backupExclusionValue(), 0); err != nil {
		return fmt.Errorf("keep the directory out of Time Machine: %w", err)
	}
	return nil
}

func checkBackupExclusion(dir int) error {
	value := make([]byte, 256)
	n, err := unix.Fgetxattr(dir, backupExclusionAttribute, value)
	if err != nil || !bytes.Equal(value[:n], backupExclusionValue()) {
		return errBackupExclusion
	}
	return nil
}
