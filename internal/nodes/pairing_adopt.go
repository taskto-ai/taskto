//go:build linux || darwin || windows

package nodes

import (
	"errors"
)

const (
	nodePairingFile     = "pairing"
	nodePairingMaxBytes = 128
)

var errNoPairingMark = errors.New("the gate did not say which pairing this is")

func adoptPairing(state nodeStateDir, mark pairingMark) error {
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

func clearNodeTerminals(state nodeStateDir) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	return clearTerminalsLocked(state)
}

func clearTerminalsLocked(state nodeStateDir) error {
	settings, err := loadNodeSettingsLocked(state)
	if err != nil || !settings.Terminals {
		return err
	}
	settings.Terminals, settings.Shell = false, ""
	return SaveNodeSettings(state, settings)
}

func (h userHost) adopt(mark pairingMark) {
	if err := adoptPairing(h.state.dir(), mark); err != nil {
		h.report("the switch for terminals could not be checked, so none opens until the node has checked it: " + err.Error())
	}
}

func (h userHost) forgetTerminals() {
	if err := clearNodeTerminals(h.state.dir()); err != nil {
		h.report("terminals could not be switched off; the next pairing switches them off: " + err.Error())
	}
}
