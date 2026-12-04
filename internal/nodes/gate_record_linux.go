package nodes

import (
	"errors"
	"io"
	"os"
)

func loadGateRecord(uid, gid uint32) (gateRecord, recordState) {
	state, err := openGateStateAt(GateStatePath, uid, gid)
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	defer func() { _ = state.Close() }()
	return readGateRecord(state, uid, gid)
}

func readGateRecord(state *os.File, uid, gid uint32) (gateRecord, recordState) {
	credentials := gateCredentials{state}
	unlock, err := credentials.lock()
	if errors.Is(err, errGatePairBusy) {
		return gateRecord{}, recordBusy
	}
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	defer unlock()
	exists, err := credentials.exists()
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	if !exists {
		return gateRecord{}, recordUnpaired
	}
	if syncDirectory(int(state.Fd())) != nil {
		return gateRecord{}, recordBusy
	}
	file, err := openGateCredential(state, uid, gid)
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	data, err := io.ReadAll(io.LimitReader(file, gateRecordLimit+1))
	_ = file.Close()
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	record, err := parseGateRecord(data)
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	return record, recordPaired
}
