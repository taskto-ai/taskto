package nodes

import (
	"encoding/json"
	"errors"
	"net/netip"

	"taskto.ai/taskto/internal/nodemodels"
)

var errNodeModelShape = errors.New("model holds one object with only \"program\" (\"ollama\" or \"lmstudio\") and \"address\" (127.0.0.1 or [::1] and a port)")

type nodeModelAddress struct {
	Program nodemodels.Program
	Address netip.AddrPort
}

func (m nodeModelAddress) set() bool { return m.Program != "" }

func parseModelSection(data []byte) (nodeModelAddress, error) {
	fields, err := strictObject(data, errNodeModelShape)
	if err != nil {
		return nodeModelAddress{}, err
	}
	var program, address string
	if len(fields) != 2 || json.Unmarshal(fields["program"], &program) != nil || json.Unmarshal(fields["address"], &address) != nil {
		return nodeModelAddress{}, errNodeModelShape
	}
	parsed, err := nodemodels.ParseAddress(address)
	if err != nil || !nodemodels.Program(program).Known() {
		return nodeModelAddress{}, errNodeModelShape
	}
	return nodeModelAddress{Program: nodemodels.Program(program), Address: parsed}, nil
}
