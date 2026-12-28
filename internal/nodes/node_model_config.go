package nodes

import (
	"encoding/json"
	"errors"
	"net/netip"

	"taskto.ai/taskto/internal/nodemodels"
)

var errNodeModelShape = errors.New("model holds one object with only \"program\" (\"ollama\", \"lmstudio\" or \"other\"), \"address\" (127.0.0.1 or [::1] and a port) and, for \"other\", \"context\" (a number of tokens), \"tools\" and \"images\" (true)")

type nodeModelAddress struct {
	Program nodemodels.Program
	Address netip.AddrPort
	Stated  nodemodels.Stated
}

func (m nodeModelAddress) set() bool { return m.Program != "" }

func (m nodeModelAddress) document() map[string]any {
	doc := map[string]any{"program": string(m.Program), "address": m.Address.String()}
	if m.Stated.Context != 0 {
		doc["context"] = m.Stated.Context
	}
	if m.Stated.Tools {
		doc["tools"] = true
	}
	if m.Stated.Images {
		doc["images"] = true
	}
	return doc
}

func parseModelSection(data []byte) (nodeModelAddress, error) {
	fields, err := strictObject(data, errNodeModelShape)
	if err != nil {
		return nodeModelAddress{}, err
	}
	var program, address string
	var stated nodemodels.Stated
	into := map[string]any{"program": &program, "address": &address, "context": &stated.Context, "tools": &stated.Tools, "images": &stated.Images}
	for name, raw := range fields {
		if into[name] == nil || json.Unmarshal(raw, into[name]) != nil {
			return nodeModelAddress{}, errNodeModelShape
		}
	}
	_, context := fields["context"]
	_, tools := fields["tools"]
	_, images := fields["images"]
	if context != (stated.Context != 0) || tools != stated.Tools || images != stated.Images {
		return nodeModelAddress{}, errNodeModelShape
	}
	parsed, err := nodemodels.ParseAddress(address)
	if err != nil || !nodemodels.Program(program).Known() || !stated.Fits(nodemodels.Program(program)) {
		return nodeModelAddress{}, errNodeModelShape
	}
	return nodeModelAddress{Program: nodemodels.Program(program), Address: parsed, Stated: stated}, nil
}
