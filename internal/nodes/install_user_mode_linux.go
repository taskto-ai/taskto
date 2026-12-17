package nodes

import (
	"errors"
	"os/user"
	"path/filepath"
)

var errUserModeInstalled = errors.New("this account has a user-mode node (a service, a program or a credential): run taskto node uninstall as that account first, then install the protected node")

func refuseUserModeInstall(login string) error {
	person, err := user.Lookup(login)
	if err != nil {
		return err
	}
	return userModeArtifacts(person.HomeDir)
}

func userModeArtifacts(home string) error {
	backend := systemdBackend{}
	unit := home
	for _, step := range backend.unitSteps() {
		unit = filepath.Join(unit, step.name)
	}
	program := home
	for _, step := range backend.programSteps() {
		program = filepath.Join(program, step.name)
	}
	for _, path := range []string{
		filepath.Join(unit, backend.unitName()),
		filepath.Join(program, userProgramName),
		filepath.Join(nodeStatePath(home), gateCredentialName),
	} {
		if exists(path) {
			return errUserModeInstalled
		}
	}
	return nil
}
