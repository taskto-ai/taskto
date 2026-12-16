package wininstall

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestGateCreationParameters(t *testing.T) {
	u := newUser(recoveryID, new(uint16))
	if windows.UTF16PtrToString(u.name) != GateName || windows.UTF16PtrToString(u.comment) != recoveryID || u.flags != gateFlags|disabled|1 || u.privilege != 1 || u.password == nil {
		t.Fatal("creation must atomically identify a disabled standard user")
	}
}

func TestLocalReadOnly(t *testing.T) {
	if _, err := GateAccount(); err != nil {
		t.Fatal("local account lookup", err)
	}
	if _, err := hiddenValue(); err != nil {
		t.Fatal("hidden entry lookup", err)
	}
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	must(t, err)
	if _, err := accountRights(sid.String()); err != nil {
		t.Fatal("read LSA rights", err)
	}
}
