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
	if err := clearPairedSwitchesLocked(state); err != nil {
		return err
	}
	return saveStateFile(state, nodePairingFile, []byte(want))
}

func clearPairedSwitches(state nodeStateDir) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	return clearPairedSwitchesLocked(state)
}

func clearPairedSwitchesLocked(state nodeStateDir) error {
	settings, err := loadNodeSettingsLocked(state)
	if err != nil {
		return err
	}
	if err := removeStateFile(state, nodeModelKeyFile); err != nil {
		return err
	}
	if !settings.Terminals && !settings.Model.set() {
		return nil
	}
	settings.Terminals, settings.Shell, settings.Model = false, "", nodeModelAddress{}
	return SaveNodeSettings(state, settings)
}

func (h userHost) adopt(mark pairingMark) {
	if err := adoptPairing(h.state.dir(), mark); err != nil {
		h.report("the switches for terminals and the model could not be checked, so neither works until the node has checked it: " + err.Error())
	}
}

func (h userHost) forgetPairedSwitches() {
	if err := clearPairedSwitches(h.state.dir()); err != nil {
		h.report("terminals and the model could not be switched off; the next pairing switches them off: " + err.Error())
	}
}
