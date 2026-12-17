//go:build linux || darwin

package nodes

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
)

const gateNodePIDBytes = 4

func encodeGateMetadata(m gateMetadata) ([]byte, error) {
	data, err := json.Marshal(m.supervisorMetadata)
	if err != nil {
		return nil, err
	}
	if len(data)+gateNodePIDBytes > supervisorMetadataLimit {
		return nil, errors.New("gate metadata too large")
	}
	if _, err = decodeSupervisorMetadata(data); err != nil {
		return nil, err
	}
	if m.NodePID <= 0 {
		return nil, errors.New("invalid gate node process ID")
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(m.NodePID)), data...), nil
}

func decodeGateMetadata(data []byte) (gateMetadata, error) {
	var zero gateMetadata
	if len(data) <= gateNodePIDBytes || len(data) > supervisorMetadataLimit {
		return zero, errors.New("invalid gate metadata size")
	}
	nodePID := binary.BigEndian.Uint32(data)
	if nodePID == 0 || nodePID > math.MaxInt32 {
		return zero, errors.New("invalid gate node process ID")
	}
	metadata, err := decodeSupervisorMetadata(data[gateNodePIDBytes:])
	if err != nil {
		return zero, err
	}
	return gateMetadata{metadata, int32(nodePID)}, nil
}
