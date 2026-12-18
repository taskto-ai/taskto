package wininstall

import (
	"errors"

	"taskto.ai/taskto/internal/winsupervisor"
)

var errNotChecked = errors.New("the check could not be run")

func inspectNodeProtection() error {
	reply, err := supervisorExchange([]byte{winsupervisor.ProtectionRequest})
	if err != nil {
		return errNotChecked
	}
	return protectionResult(reply)
}

func protectionResult(reply []byte) error {
	answer, ok := winsupervisor.DecodeProtection(reply)
	switch {
	case !ok:
		return errNotChecked
	case answer == winsupervisor.ProtectionHolds:
		return nil
	case answer == winsupervisor.ProtectionBroken:
		return ErrDoctor
	}
	return errNotChecked
}
