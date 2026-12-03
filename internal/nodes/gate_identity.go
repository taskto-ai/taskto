package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

var gateIdentityMagic = []byte("taskto-gate-id\x00\x01")

const gateIdentitySize = 16 + 4 + 4 + 4

type gateIdentity struct {
	PID int32
	UID uint32
	GID uint32
}

func (id gateIdentity) encode() ([]byte, error) {
	if err := id.check(); err != nil {
		return nil, err
	}
	pid := id.PID
	if pid <= 0 {
		return nil, errors.New("invalid gate identity")
	}
	frame := make([]byte, 0, gateIdentitySize)
	frame = append(frame, gateIdentityMagic...)
	frame = binary.BigEndian.AppendUint32(frame, uint32(pid))
	frame = binary.BigEndian.AppendUint32(frame, id.UID)
	frame = binary.BigEndian.AppendUint32(frame, id.GID)
	return frame, nil
}

func decodeGateIdentity(frame []byte) (gateIdentity, error) {
	if len(frame) != gateIdentitySize || !bytes.Equal(frame[:len(gateIdentityMagic)], gateIdentityMagic) {
		return gateIdentity{}, errors.New("invalid gate identity frame")
	}
	rest := frame[len(gateIdentityMagic):]
	pid := binary.BigEndian.Uint32(rest[0:4])
	if pid == 0 || pid > math.MaxInt32 {
		return gateIdentity{}, errors.New("invalid gate identity")
	}
	id := gateIdentity{
		PID: int32(pid),
		UID: binary.BigEndian.Uint32(rest[4:8]),
		GID: binary.BigEndian.Uint32(rest[8:12]),
	}
	if err := id.check(); err != nil {
		return gateIdentity{}, err
	}
	return id, nil
}

func (id gateIdentity) check() error {
	if id.PID <= 0 || id.UID == 0 || id.GID == 0 || id.UID == ^uint32(0) || id.GID == ^uint32(0) {
		return errors.New("invalid gate identity")
	}
	return nil
}

func sameID(got int, want uint32) bool {
	v := int64(got)
	return v >= math.MinInt32 && v <= math.MaxUint32 && uint32(v&math.MaxUint32) == want
}

func gateIDsMatch(ruid, euid, suid, rgid, egid, sgid int, uid, gid uint32) bool {
	return sameID(ruid, uid) && sameID(euid, uid) && sameID(suid, uid) && sameID(rgid, gid) && sameID(egid, gid) && sameID(sgid, gid)
}

func (id gateIdentity) differsFromNode(pid int32, uid, gid uint32) error {
	if id.PID == pid || id.UID == uid || id.GID == gid {
		return errors.New("gate identity is not distinct from the node")
	}
	return nil
}
