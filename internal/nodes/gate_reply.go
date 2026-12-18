package nodes

import (
	"encoding/binary"
	"io"
)

func encodeGateReply(seq uint64, status pairStatus, phrase string) ([]byte, error) {
	reply, err := encodePairReply(status, phrase)
	if err != nil {
		return nil, err
	}
	return append(binary.BigEndian.AppendUint64(nil, seq), reply...), nil
}

func readGateReply(r io.Reader, seq uint64) (pairStatus, string, error) {
	var head [8]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, "", err
	}
	if binary.BigEndian.Uint64(head[:]) != seq {
		return 0, "", errPairRequest
	}
	return readPairReply(r)
}
