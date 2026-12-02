package nodes

import (
	"bytes"
	"testing"
)

func TestGateIdentityFrameRoundTrip(t *testing.T) {
	id := gateIdentity{PID: 4242, UID: 4000000000, GID: 4000000001}
	frame, err := id.encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(frame) != gateIdentitySize {
		t.Fatalf("frame size %d", len(frame))
	}
	decoded, err := decodeGateIdentity(frame)
	if err != nil || decoded != id {
		t.Fatalf("decoded %+v, %v", decoded, err)
	}
}

func TestGateIdentityFrameRefusesWhatIsNotExact(t *testing.T) {
	good, err := gateIdentity{PID: 10, UID: 20, GID: 30}.encode()
	if err != nil {
		t.Fatal(err)
	}
	with := func(edit func([]byte) []byte) []byte { return edit(bytes.Clone(good)) }
	for name, frame := range map[string][]byte{
		"empty":        nil,
		"short":        good[:len(good)-1],
		"long":         append(bytes.Clone(good), 0),
		"magic":        with(func(b []byte) []byte { b[0] ^= 1; return b }),
		"version":      with(func(b []byte) []byte { b[len(gateIdentityMagic)-1] = 2; return b }),
		"zero pid":     with(func(b []byte) []byte { clear(b[16:20]); return b }),
		"negative pid": with(func(b []byte) []byte { b[16] = 0x80; return b }),
		"zero uid":     with(func(b []byte) []byte { clear(b[20:24]); return b }),
		"zero gid":     with(func(b []byte) []byte { clear(b[24:28]); return b }),
		"all-ones uid": with(func(b []byte) []byte { copy(b[20:24], []byte{255, 255, 255, 255}); return b }),
		"all-ones gid": with(func(b []byte) []byte { copy(b[24:28], []byte{255, 255, 255, 255}); return b }),
	} {
		if id, err := decodeGateIdentity(frame); err == nil {
			t.Errorf("%s: accepted %+v", name, id)
		}
	}
}

func TestGateIdentityIsNotMadeFromAnInvalidIdentity(t *testing.T) {
	for _, id := range []gateIdentity{{}, {PID: -1, UID: 1, GID: 1}, {PID: 1, UID: 0, GID: 1}, {PID: 1, UID: 1, GID: 0}, {PID: 1, UID: ^uint32(0), GID: 1}, {PID: 1, UID: 1, GID: ^uint32(0)}} {
		if frame, err := id.encode(); err == nil || frame != nil {
			t.Errorf("encoded %+v", id)
		}
	}
}

func TestGateIdentityMustDifferFromTheNode(t *testing.T) {
	gate := gateIdentity{PID: 10, UID: 20, GID: 30}
	if err := gate.differsFromNode(11, 21, 31); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		pid      int32
		uid, gid uint32
	}{{10, 21, 31}, {11, 20, 31}, {11, 21, 30}} {
		if err := gate.differsFromNode(tc.pid, tc.uid, tc.gid); err == nil {
			t.Errorf("accepted node %+v", tc)
		}
	}
}
