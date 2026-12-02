package nodes

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const installerGateAccount = "taskto-node"

func ProvisionInstallerAccounts(name string) error {
	return provisionInstallerAccountsAt(name, "/etc/passwd", supervisorMetadataPath)
}

func provisionInstallerAccountsAt(name, accountsPath, metadataPath string) error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return errors.New("installer requires root")
	}
	if !validInstallerName(name) || name == installerGateAccount {
		return errors.New("invalid node account name")
	}
	selected, err := resolveInstallerAccounts(name, accountsPath)
	if err != nil {
		return err
	}
	return provisionSupervisorMetadataAt(metadataPath, selected)
}

func resolveInstallerAccounts(name, accountsPath string) (supervisorMetadata, error) {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return supervisorMetadata{}, errors.New("installer requires root")
	}
	if !validInstallerName(name) || name == installerGateAccount {
		return supervisorMetadata{}, errors.New("invalid node account name")
	}
	accounts, err := readInstallerAccounts(accountsPath)
	if err != nil {
		return supervisorMetadata{}, err
	}
	node, nok := accounts[name]
	gate, gok := accounts[installerGateAccount]
	if !nok || !gok {
		return supervisorMetadata{}, errors.New("installer account missing")
	}
	selected := supervisorMetadata{gate.uid, gate.gid, node.uid, node.gid, node.home}
	if err := validateInstallerSelection(selected); err != nil {
		return supervisorMetadata{}, err
	}
	return selected, nil
}

type installerAccount struct {
	uid, gid uint32
	home     string
}

func validInstallerName(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	numeric := true
	for _, c := range s {
		if c < '0' || c > '9' {
			numeric = false
		}
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-", c) {
			return false
		}
	}
	return !numeric
}

func readInstallerAccounts(path string) (map[string]installerAccount, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errors.New("invalid account path")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			_ = unix.Close(fd)
			return nil, errors.New("untrusted account directory")
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, part, flags, 0)
		_ = unix.Close(fd)
		if e != nil {
			return nil, fmt.Errorf("open accounts: %w", e)
		}
		fd = next
	}
	file := os.NewFile(uintptr(fd), "local accounts")
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Mode&0022 != 0 || st.Size > 1<<20 {
		return nil, errors.New("untrusted account file")
	}
	accounts := make(map[string]installerAccount)
	uids := make(map[uint32]bool)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) != 7 || fields[0] == "" {
			return nil, errors.New("invalid account record")
		}
		uid, e1 := strconv.ParseUint(fields[2], 10, 32)
		gid, e2 := strconv.ParseUint(fields[3], 10, 32)
		if e1 != nil || e2 != nil {
			return nil, errors.New("invalid account identity")
		}
		if _, exists := accounts[fields[0]]; exists || uids[uint32(uid)] {
			return nil, errors.New("ambiguous account record")
		}
		accounts[fields[0]] = installerAccount{uint32(uid), uint32(gid), fields[5]}
		uids[uint32(uid)] = true
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read accounts: %w", err)
	}
	return accounts, nil
}
