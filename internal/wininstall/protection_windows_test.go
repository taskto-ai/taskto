package wininstall

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/wintest"
)

const recoveryID = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

type sam struct {
	a               Account
	flags           uint32
	groups, rights  []string
	hidden, swapped bool
	fail            string
	steps           []string
}

func (s *sam) step(name string) error {
	s.steps = append(s.steps, name)
	if s.fail == name {
		s.fail = ""
		return ErrState
	}
	return nil
}

func (s *sam) ops() gateOperations {
	return gateOperations{
		account: func() (Account, uint32, error) { return s.a, s.flags, nil },
		add: func(id string) error {
			s.a = Account{gateSID, id}
			s.flags = gateFlags | disabled
			s.groups = []string{"Users"}
			return s.step("create")
		},
		setDisabled: func(off bool) error {
			if off {
				s.flags |= disabled
				return s.step("disable")
			}
			if !s.hidden || !slices.Equal(s.rights, gateRights[:]) || len(s.groups) != 0 {
				panic("enabled without protection")
			}
			s.flags &^= disabled
			return s.step("enable")
		},
		groups:       func() ([]string, error) { return s.groups, nil },
		defaultGroup: func(name string) bool { return name == "Users" },
		leaveUsers: func(sid, group string) error {
			if sid != gateSID || group != "Users" {
				return ErrConflict
			}
			s.groups = nil
			return s.step("leave")
		},
		rights: func(string) ([]string, error) { return s.rights, nil },
		changeRights: func(_ string, add bool) error {
			if add {
				s.rights = slices.Clone(gateRights[:])
				return s.step("deny")
			}
			if s.swapped {
				s.a.SID = "S-1-5-21-1-2-3-1009"
			}
			s.rights = nil
			return s.step("revoke")
		},
		hidden: func() (bool, error) { return s.hidden, nil },
		hide: func(hide bool) error {
			s.hidden = hide
			if hide {
				return s.step("hide")
			}
			return s.step("show")
		},
		delete: func() error { s.a = Account{}; return s.step("delete") },
	}
}

func TestGateProtectionRecovers(t *testing.T) {
	order := []string{"create", "leave", "deny", "hide", "enable", "disable", "show", "revoke", "delete"}
	for _, step := range order[:len(order)-1] {
		t.Run(step, func(t *testing.T) {
			s := sam{fail: step}
			g := s.ops()
			ctx := t.Context()
			err := g.CreateAccount(ctx, recoveryID)
			if err != nil && (step != "create" || s.a.Comment != recoveryID) {
				t.Fatal(err)
			}
			if err := g.ProtectAccount(ctx, gateSID); err != nil && s.flags&disabled == 0 && step != "enable" {
				t.Fatal("enabled on failure")
			}
			must(t, g.ProtectAccount(ctx, gateSID))
			must(t, g.verify(gateSID, false))
			if err := g.RemoveAccount(ctx, gateSID); err != nil {
				must(t, g.RemoveAccount(ctx, gateSID))
			}
			if !slices.Equal(s.steps, order) || s.a != (Account{}) || s.hidden || len(s.rights) != 0 {
				t.Fatal(s.steps)
			}
		})
	}
}

func TestGateRechecksBeforeDelete(t *testing.T) {
	s := sam{swapped: true}
	g := s.ops()
	must(t, g.CreateAccount(t.Context(), recoveryID))
	must(t, g.ProtectAccount(t.Context(), gateSID))
	if !errors.Is(g.RemoveAccount(t.Context(), gateSID), ErrConflict) || slices.Contains(s.steps, "delete") {
		t.Fatal("deleted replacement", s.steps)
	}
}

func TestGateRefusesForeignState(t *testing.T) {
	s := sam{hidden: true}
	g := s.ops()
	ctx := t.Context()
	if g.CreateAccount(ctx, recoveryID) == nil || len(s.steps) > 0 {
		t.Fatal("claimed hidden entry")
	}
	s.hidden = false
	must(t, g.CreateAccount(ctx, recoveryID))
	s.groups = []string{"Administrators"}
	if g.ProtectAccount(ctx, gateSID) == nil {
		t.Fatal("accepted privileged user")
	}
	s.groups = nil
	s.rights = []string{"SeDebugPrivilege"}
	if g.ProtectAccount(ctx, gateSID) == nil || len(s.steps) != 1 {
		t.Fatal("accepted extra right")
	}
	s.rights = nil
	must(t, g.ProtectAccount(ctx, gateSID))
	for i := range gateRights {
		s.rights = slices.Delete(slices.Clone(gateRights[:]), i, i+1)
		if g.verify(gateSID, false) == nil || g.ProtectAccount(ctx, gateSID) == nil {
			t.Fatal("accepted missing right", i)
		}
	}
}

func TestGateRightsAreTheOnesTheSupervisorsTestsGrant(t *testing.T) {
	want := append(slices.Clone(wintest.DenyLogon), wintest.BatchLogon)
	if !slices.Equal(gateRights[:], want) {
		t.Fatalf("%v != %v", gateRights, want)
	}
}

var firstInstallerRights = []string{"SeDenyInteractiveLogonRight", "SeDenyRemoteInteractiveLogonRight", "SeDenyNetworkLogonRight", "SeDenyBatchLogonRight"}

func TestProtectionKnowsEveryRightsSetAnInstallerMade(t *testing.T) {
	for name, tt := range map[string]struct {
		rights   []string
		ok, fail bool
	}{
		"none":            {nil, false, false},
		"current":         {gateRights[:], true, false},
		"first installer": {firstInstallerRights, false, false},
		"half migrated":   {append(slices.Clone(gateRights[:]), "SeDenyBatchLogonRight"), false, false},
		"foreign":         {append(slices.Clone(gateRights[:]), "SeDebugPrivilege"), false, true},
		"twice":           {append(slices.Clone(gateRights[:]), gateRights[0]), false, true},
	} {
		ok, err := protection(tt.rights)
		if ok != tt.ok || (err != nil) != tt.fail {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
}

func installedWithFirstInstaller() *sam {
	return &sam{a: Account{gateSID, recoveryID}, flags: gateFlags, hidden: true, rights: slices.Clone(firstInstallerRights)}
}

func TestUpdateMovesAnInstallOfTheFirstInstallerToTheCurrentRights(t *testing.T) {
	s := installedWithFirstInstaller()
	g := s.ops()
	if g.verify(gateSID, false) == nil {
		t.Fatal("the old rights were accepted as current")
	}
	must(t, g.migrate(gateSID))
	must(t, g.verify(gateSID, false))
	if !slices.Equal(s.rights, gateRights[:]) || s.flags&disabled != 0 {
		t.Fatal(s.rights)
	}
	s.steps = nil
	must(t, g.migrate(gateSID))
	if len(s.steps) != 0 {
		t.Fatal("a current install was changed", s.steps)
	}
	s.rights = append(s.rights, "SeDebugPrivilege")
	if g.migrate(gateSID) == nil {
		t.Fatal("foreign rights were migrated")
	}
}

func TestUninstallOfTheFirstInstallerLeavesNothing(t *testing.T) {
	s := installedWithFirstInstaller()
	must(t, s.ops().RemoveAccount(t.Context(), gateSID))
	if s.a != (Account{}) || s.hidden || len(s.rights) != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestUninstallValidatesBeforeChangingAnything(t *testing.T) {
	s := installedWithFirstInstaller()
	s.rights = append(s.rights, "SeDebugPrivilege")
	if s.ops().RemoveAccount(t.Context(), gateSID) == nil || len(s.steps) != 0 || s.flags&disabled != 0 || !s.hidden {
		t.Fatalf("a refused removal changed the machine: %v", s.steps)
	}
}

func TestOnlyTheStatesAnInstallerCanLeaveAreRepairable(t *testing.T) {
	all := append(slices.Clone(gateRights[:]), "SeDenyBatchLogonRight")
	exact := map[string]bool{
		"":          false,
		"0,1,2,4":   false,
		"0,1,2,3":   true,
		"0,1,2,3,4": false,
	}
	for mask := 0; mask < 1<<len(all); mask++ {
		var rights []string
		var key []string
		for i, name := range all {
			if mask&(1<<i) != 0 {
				rights = append(rights, name)
				key = append(key, strconv.Itoa(i))
			}
		}
		ok, err := protection(rights)
		want, known := exact[strings.Join(key, ",")]
		if known && (err != nil || ok != want) || !known && (err == nil || ok) {
			t.Errorf("%v: %v %v", rights, ok, err)
		}
	}
}

func TestAConflictingRightsStateChangesNothing(t *testing.T) {
	for _, rights := range [][]string{{"SeBatchLogonRight", "SeDenyInteractiveLogonRight", "SeDenyRemoteInteractiveLogonRight"}, {"SeDenyNetworkLogonRight"}} {
		s := installedWithFirstInstaller()
		s.rights = rights
		g := s.ops()
		if g.migrate(gateSID) == nil || g.RemoveAccount(t.Context(), gateSID) == nil || len(s.steps) != 0 {
			t.Fatalf("%v: %v", rights, s.steps)
		}
	}
}
