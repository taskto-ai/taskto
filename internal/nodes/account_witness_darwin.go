package nodes

import (
	"encoding/binary"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

const witnessGateAccount = "_taskto-node"

const witnessLoginCharacters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-"

func validWitnessLogin(login string) bool {
	if login == "" || len(login) > 256 || login == witnessGateAccount || strings.Trim(login, "0123456789") == "" {
		return false
	}
	for _, c := range login {
		if !strings.ContainsRune(witnessLoginCharacters, c) {
			return false
		}
	}
	return true
}

func captureAccountWitnessFD(login string, fd int) (accountWitness, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return accountWitness{}, fmt.Errorf("inspect the person's home: %w", err)
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return accountWitness{}, fmt.Errorf("inspect the person's home filesystem: %w", err)
	}
	filesystem, err := binary.Append(nil, binary.BigEndian, fs.Fsid.Val)
	if err != nil || st.Btim.Nsec < 0 || st.Btim.Nsec >= 1_000_000_000 {
		return accountWitness{}, errNoBirthTime
	}
	w := accountWitness{
		NodeLogin:     login,
		HomeSubvolume: binary.BigEndian.Uint64(filesystem),
		HomeIno:       st.Ino,
		BirthSec:      st.Btim.Sec,
		BirthNsec:     uint32(st.Btim.Nsec),
	}
	if !w.valid() {
		return accountWitness{}, errNoBirthTime
	}
	return w, nil
}
