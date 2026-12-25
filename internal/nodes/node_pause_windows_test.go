package nodes

import "testing"

func TestWindowsPauseIsKeptBesideTheOtherSettingsAndADamagedFileIsPaused(t *testing.T) {
	state := windowsUserState(t)
	paused := PauseSwitch(state)
	if err := ChangeNodeSetting(state, "updates", UpdateOff, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if err := SetNodePaused(state, want); err != nil || paused() != want {
			t.Fatalf("want %v: %v", want, err)
		}
		if settings, err := LoadNodeSettings(state); err != nil || settings.Updates != UpdateOff {
			t.Fatalf("%+v %v", settings, err)
		}
	}
	if _, err := parseNodeConfig([]byte(`{"paused":"yes"}`)); err == nil {
		t.Fatal("a pause that is not true or false was accepted")
	}
}
