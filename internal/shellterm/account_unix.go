//go:build linux || darwin

package shellterm

import (
	"context"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultShell  = "/bin/sh"
	accountWait   = 5 * time.Second
	accountFields = 7
)

func LookupAccount(ctx context.Context) (Account, error) {
	ctx, cancel := context.WithTimeout(ctx, accountWait)
	defer cancel()
	entries, err := accountEntries(ctx, os.Getuid())
	if err != nil {
		return Account{}, ErrAccount
	}
	return parseAccount(entries, os.Getuid())
}

func parseAccount(entries string, uid int) (Account, error) {
	for line := range strings.Lines(entries) {
		fields := strings.Split(strings.TrimRight(line, "\n"), ":")
		if len(fields) < accountFields || fields[2] != strconv.Itoa(uid) {
			continue
		}
		a := Account{Name: fields[0], Home: fields[len(fields)-2], Shell: fields[len(fields)-1]}
		if a.Shell == "" {
			a.Shell = defaultShell
		}
		if !a.valid() {
			return Account{}, ErrAccount
		}
		return a, nil
	}
	return Account{}, ErrAccount
}

func ownedBySelf(_ *os.Root, info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
