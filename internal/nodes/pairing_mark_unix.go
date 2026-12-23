//go:build linux || darwin

package nodes

import (
	"errors"
	"os"
)

const (
	nodePairingFile     = "pairing"
	nodePairingMaxBytes = 128
)

var errNoPairingMark = errors.New("the gate did not say which pairing this is")

func adoptPairing(state *os.Root, mark pairingMark) error {
	if !mark.known() {
		return errNoPairingMark
	}
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	want := mark.String() + "\n"
	last, found, err := readStateFile(state, nodePairingFile, nodePairingFile, nodePairingMaxBytes)
	if err != nil {
		return err
	}
	if found && string(last) == want {
		return nil
	}
	if err := clearTerminalsLocked(state); err != nil {
		return err
	}
	return saveStateFile(state, nodePairingFile, []byte(want))
}

func clearNodeTerminals(state *os.Root) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	return clearTerminalsLocked(state)
}

func clearTerminalsLocked(state *os.Root) error {
	settings, err := loadNodeSettingsLocked(state)
	if err != nil || !settings.Terminals {
		return err
	}
	settings.Terminals = false
	return SaveNodeSettings(state, settings)
}
