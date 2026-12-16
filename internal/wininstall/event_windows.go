package wininstall

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/eventlog"
)

const (
	application = `SYSTEM\CurrentControlSet\Services\EventLog\Application`
	messageFile = `%SystemRoot%\System32\EventCreate.exe`
	eventTypes  = eventlog.Info | eventlog.Warning | eventlog.Error
)

type sourceState int

const (
	noSource sourceState = iota
	stagingSource
	registeredSource
)

type sourceValues interface {
	Stat() (*registry.KeyInfo, error)
	GetStringValue(string) (string, uint32, error)
	GetIntegerValue(string) (uint64, uint32, error)
}

// Match the eventlog.InstallAsEventCreate values plus the owning installation.
// A staging key can contain a prefix of these writes after interruption.
func checkSource(k sourceValues, id string, staging bool) error {
	info, err := k.Stat()
	if err != nil || info.SubKeyCount != 0 || info.ValueCount > 4 || (!staging && info.ValueCount != 4) || info.MaxValueLen > 512 {
		return ErrConflict
	}
	if info.ValueCount > 0 {
		value, kind, err := k.GetStringValue("TasktoInstall")
		if err != nil || kind != registry.SZ || value != id {
			return ErrConflict
		}
	}
	if info.ValueCount > 1 {
		value, kind, err := k.GetIntegerValue("CustomSource")
		if err != nil || kind != registry.DWORD || value != 1 {
			return ErrConflict
		}
	}
	if info.ValueCount > 2 {
		value, kind, err := k.GetStringValue("EventMessageFile")
		if err != nil || kind != registry.EXPAND_SZ || value != messageFile {
			return ErrConflict
		}
	}
	if info.ValueCount == 4 {
		value, kind, err := k.GetIntegerValue("TypesSupported")
		if err != nil || kind != registry.DWORD || value != eventTypes {
			return ErrConflict
		}
	}
	return nil
}

func stagedSource(id string) string { return GateName + ".install-" + id }

func eventSource(id string) (sourceState, error) {
	state := noSource
	for _, name := range []string{GateName, stagedSource(id)} {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, application+`\`+name, registry.READ)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return noSource, ErrState
		}
		defer key.Close()
		if id == "" || state != noSource || checkSource(key, id, name != GateName) != nil {
			return noSource, ErrConflict
		}
		state = registeredSource
		if name != GateName {
			state = stagingSource
		}
	}
	return state, nil
}

func registerSource(id string) error {
	state, err := eventSource(id)
	if err != nil || state == registeredSource {
		return err
	}
	parent, err := registry.OpenKey(registry.LOCAL_MACHINE, application, registry.CREATE_SUB_KEY)
	if err != nil {
		return ErrState
	}
	defer parent.Close()
	key, existing, err := registry.CreateKey(parent, stagedSource(id), registry.READ|registry.WRITE|windows.DELETE)
	if err != nil {
		return ErrState
	}
	defer key.Close()
	if existing && (state != stagingSource || checkSource(key, id, true) != nil) {
		return ErrConflict
	}
	if key.SetStringValue("TasktoInstall", id) != nil || key.SetDWordValue("CustomSource", 1) != nil ||
		key.SetExpandStringValue("EventMessageFile", messageFile) != nil || key.SetDWordValue("TypesSupported", eventTypes) != nil ||
		checkSource(key, id, false) != nil {
		return ErrState
	}
	// RegRenameKey with a nil subkey renames this open key without replacement.
	target := windows.StringToUTF16Ptr(GateName)
	status, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegRenameKey").Call(uintptr(key), 0, uintptr(unsafe.Pointer(target)))
	if status != 0 {
		return ErrState
	}
	return nil
}

func unregisterSource(id string) error {
	state, err := eventSource(id)
	if err != nil || state == noSource {
		return err
	}
	name := GateName
	if state == stagingSource {
		name = stagedSource(id)
	}
	return registry.DeleteKey(registry.LOCAL_MACHINE, application+`\`+name)
}
