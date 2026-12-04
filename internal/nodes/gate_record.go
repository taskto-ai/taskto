package nodes

import (
	"errors"
	"strings"
)

const gateRecordLimit = 1024

var errGateRecord = errors.New("the gate's pairing record is not usable")

type recordState int

const (
	recordUnpaired recordState = iota
	recordPaired
	recordBusy
	recordUnknown
)

type gateRecord struct {
	credential string
	server     string
}

func (r gateRecord) encode() string { return r.credential + "\n" + r.server + "\n" }

func parseGateRecord(data []byte) (gateRecord, error) {
	text := string(data)
	if len(data) == 0 || len(data) > gateRecordLimit || !strings.HasSuffix(text, "\n") {
		return gateRecord{}, errGateRecord
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 2 || !validPairCredential(lines[0]) || validPairServer(lines[1]) != nil {
		return gateRecord{}, errGateRecord
	}
	return gateRecord{credential: lines[0], server: lines[1]}, nil
}
