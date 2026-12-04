//go:build linux

package browser

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

func processStart(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, fs.ErrNotExist) {
		return "", errNoProcess
	}
	if err != nil {
		return "", err
	}
	rest := string(b)
	i := strings.LastIndexByte(rest, ')')
	if i < 0 {
		return "", errors.New("unreadable process status")
	}
	fields := strings.Fields(rest[i+1:])
	if len(fields) < 20 {
		return "", errors.New("unreadable process status")
	}
	return fields[19], nil
}

func bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return "", errors.New("unreadable boot id")
	}
	return id, nil
}
