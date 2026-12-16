package winpipe

import (
	"bytes"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLaunchChecksEveryIdentityField(t *testing.T) {
	account, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	must(t, err)
	service, err := windows.StringToSid("S-1-5-21-1-2-3-1002")
	must(t, err)
	other, err := windows.StringToSid("S-1-5-21-1-2-3-1003")
	must(t, err)
	name := NewName()
	node := Identity{123, windows.Filetime{LowDateTime: 1}, account, 5}
	gate := Identity{124, windows.Filetime{LowDateTime: 2}, service, 0}
	data, err := encodeLaunch(name, "unknown", node, gate)
	must(t, err)
	got, err := decodeLaunch(data, name, "unknown", node)
	must(t, err)
	for _, previous := range []string{"", "gone", "invalid"} {
		if _, err := decodeLaunch(data, name, previous, node); err == nil {
			t.Fatal("accepted conflicting reboot evidence")
		}
	}
	if got.PID != gate.PID || got.Created != gate.Created || got.Session != 0 || !got.SID.Equals(service) {
		t.Fatal("lost gate identity")
	}
	for _, mutate := range []func(*Identity){
		func(id *Identity) { id.PID++ },
		func(id *Identity) { id.Created.LowDateTime++ },
		func(id *Identity) { id.SID = other },
		func(id *Identity) { id.Session++ },
		func(id *Identity) { id.Session = 0 },
	} {
		wrong := node
		mutate(&wrong)
		if _, err := decodeLaunch(data, name, "unknown", wrong); err == nil {
			t.Fatal("accepted another launch")
		}
	}
	for _, mutate := range []func(*Identity){
		func(id *Identity) { id.PID = node.PID },
		func(id *Identity) { id.PID = 0 },
		func(id *Identity) { id.Created = windows.Filetime{} },
		func(id *Identity) { id.SID = account },
		func(id *Identity) { id.SID = nil },
		func(id *Identity) { id.Session = 1 },
	} {
		wrong := gate
		mutate(&wrong)
		if _, err := encodeLaunch(name, "unknown", node, wrong); err == nil {
			t.Fatal("accepted invalid gate")
		}
	}
	if _, err := decodeLaunch(data, NewName(), "unknown", node); err == nil {
		t.Fatal("reused pipe")
	}
	for _, bad := range [][]byte{nil, data[:len(data)-1], append(bytes.Clone(data), ' '), bytes.Replace(data, []byte("{"), []byte("{\"extra\":true,"), 1)} {
		if _, err := decodeLaunch(bad, name, "unknown", node); err == nil {
			t.Fatal("noncanonical launch")
		}
	}
}
