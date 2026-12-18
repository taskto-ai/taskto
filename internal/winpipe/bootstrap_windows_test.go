package winpipe

import (
	"bytes"
	"encoding/binary"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBootstrapCarriesOnlyAValidNodeIdentity(t *testing.T) {
	sid, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	must(t, err)
	good := Identity{123, windows.Filetime{LowDateTime: 7, HighDateTime: 9}, sid, 3}
	var wire bytes.Buffer
	must(t, WriteBootstrap(&wire, good))
	got, err := ReadBootstrap(bytes.NewReader(wire.Bytes()))
	must(t, err)
	if got.PID != good.PID || got.Created != good.Created || !got.SID.Equals(sid) || got.Session != good.Session {
		t.Fatalf("lost a field: %+v", got)
	}
	system, err := windows.StringToSid("S-1-5-18")
	must(t, err)
	for name, bad := range map[string]Identity{
		"no process": {0, good.Created, sid, 3},
		"no time":    {123, windows.Filetime{}, sid, 3},
		"no sid":     {123, good.Created, nil, 3},
		"system":     {123, good.Created, system, 3},
		"session 0":  {123, good.Created, sid, 0},
		"no session": {123, good.Created, sid, ^uint32(0)},
	} {
		if err := WriteBootstrap(&bytes.Buffer{}, bad); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	frame := wire.Bytes()
	for name, bad := range map[string][]byte{
		"empty":     nil,
		"short":     frame[:len(frame)-1],
		"zero":      {0, 0},
		"too large": binary.BigEndian.AppendUint16(nil, bootstrapLimit+1),
		"extra key": append(binary.BigEndian.AppendUint16(nil, 14), []byte(`{"extra":true}`)...),
		"not json":  append(binary.BigEndian.AppendUint16(nil, 3), []byte(`abc`)...),
	} {
		if _, err := ReadBootstrap(bytes.NewReader(bad)); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	spaced := bytes.Replace(frame[2:], []byte("{"), []byte("{ "), 1)
	if _, err := ReadBootstrap(bytes.NewReader(append(binary.BigEndian.AppendUint16(nil, uint16(len(spaced))), spaced...))); err == nil {
		t.Error("a noncanonical body was read")
	}
}
