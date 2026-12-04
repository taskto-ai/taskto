package nodes

import (
	"errors"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	gateRecordLimit        = 1024
	gateRecordAccountBytes = 19 + 1 + 32 + 1
)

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
	account    cliowner.Account
}

func (r gateRecord) encode() string {
	return r.credential + "\n" + r.server + "\n" + strconv.FormatInt(r.account.User, 10) + "\n" + r.account.Identity + "\n"
}

func parseGateRecord(data []byte) (gateRecord, error) {
	text := string(data)
	if len(data) == 0 || len(data) > gateRecordLimit || !strings.HasSuffix(text, "\n") {
		return gateRecord{}, errGateRecord
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 4 || !validPairCredential(lines[0]) || validPairServer(lines[1]) != nil {
		return gateRecord{}, errGateRecord
	}
	user, err := strconv.ParseInt(lines[2], 10, 64)
	account := cliowner.Account{User: user, Identity: lines[3]}
	if err != nil || strconv.FormatInt(user, 10) != lines[2] || !account.Valid() {
		return gateRecord{}, errGateRecord
	}
	return gateRecord{credential: lines[0], server: lines[1], account: account}, nil
}
