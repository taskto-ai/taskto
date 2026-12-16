//go:build linux || darwin

package nodes

import (
	"errors"
	"io"
	"os"
	"sync"
)

func loadGateRecord(uid, gid uint32) (gateRecord, recordState) {
	state, err := openGateStateAt(GateStatePath, uid, gid)
	if err != nil {
		return gateRecord{}, recordUnknown
	}
	defer func() { _ = state.Close() }()
	return readGateRecord(state, uid, gid)
}

var gateRecordReads sync.Mutex

func readGateRecord(state *os.File, uid, gid uint32) (gateRecord, recordState) {
	return readRecordWith(state, func(dir *os.File) (*os.File, error) { return openGateCredential(dir, uid, gid) })
}

func readUserRecord(state *os.File, uid uint32) (gateRecord, recordState) {
	return readRecordWith(state, func(dir *os.File) (*os.File, error) { return openUserCredential(dir, uid) })
}

func readRecordWith(state *os.File, open func(*os.File) (*os.File, error)) (gateRecord, recordState) {
	gateRecordReads.Lock()
	defer gateRecordReads.Unlock()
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
	if credentials.syncEntries() != nil {
		return gateRecord{}, recordBusy
	}
	file, err := open(state)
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
