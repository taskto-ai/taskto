package wininstall

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

type mockSource struct {
	count    uint32
	children uint32
	wrong    string
}

func (k mockSource) Stat() (*registry.KeyInfo, error) {
	return &registry.KeyInfo{SubKeyCount: k.children, ValueCount: k.count, MaxValueLen: 100}, nil
}
func (k mockSource) GetStringValue(name string) (string, uint32, error) {
	if k.wrong == name {
		return "unexpected", registry.SZ, nil
	}
	switch name {
	case "TasktoInstall":
		return recoveryID, registry.SZ, nil
	case "EventMessageFile":
		return messageFile, registry.EXPAND_SZ, nil
	}
	return "", 0, ErrState
}
func (k mockSource) GetIntegerValue(name string) (uint64, uint32, error) {
	if k.wrong == name {
		return 1, registry.QWORD, nil
	}
	switch name {
	case "CustomSource":
		return 1, registry.DWORD, nil
	case "TypesSupported":
		return eventTypes, registry.DWORD, nil
	}
	return 0, 0, ErrState
}

func TestEventSourceChecksEveryWrite(t *testing.T) {
	for count := uint32(0); count <= 4; count++ {
		key := mockSource{count: count}
		must(t, checkSource(key, recoveryID, true))
		if (checkSource(key, recoveryID, false) == nil) != (count == 4) {
			t.Fatal("accepted incomplete published source", count)
		}
	}
	for _, key := range []mockSource{
		{count: 5},
		{count: 4, children: 1},
		{count: 4, wrong: "TasktoInstall"},
		{count: 4, wrong: "CustomSource"},
		{count: 4, wrong: "EventMessageFile"},
		{count: 4, wrong: "TypesSupported"},
	} {
		if checkSource(key, recoveryID, true) == nil || checkSource(key, recoveryID, false) == nil {
			t.Fatal("accepted foreign event source", key)
		}
	}
}
