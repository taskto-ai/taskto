//go:build linux || darwin

package nodes

import (
	"errors"
	"os"
	"path/filepath"
)

var errSharedACL = errors.New("an access list on the node's state directory or credential lets another account in: remove it with chmod -R -N on the state directory, then try again")

func refuseSharedACL(state string) error {
	paths := []string{state}
	credential := filepath.Join(state, gateCredentialName)
	if _, err := os.Lstat(credential); err == nil {
		paths = append(paths, credential)
	}
	for _, path := range paths {
		shared, err := grantsOthers(path)
		if err != nil || shared {
			return errSharedACL
		}
	}
	return nil
}
