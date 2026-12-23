package nodes

import (
	"crypto/sha256"
	"encoding/hex"
)

const pairingMarkLen = sha256.Size

type pairingMark [pairingMarkLen]byte

func pairingMarkOf(credential string) pairingMark {
	return sha256.Sum256([]byte("taskto node pairing v1\n" + credential))
}

func (m pairingMark) known() bool { return m != pairingMark{} }

func (m pairingMark) String() string { return hex.EncodeToString(m[:]) }
