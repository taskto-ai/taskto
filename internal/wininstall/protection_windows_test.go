package wininstall

import (
	"errors"
	"slices"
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
			if !s.hidden || !slices.Equal(s.rights, denyRights[:]) || len(s.groups) != 0 {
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
				s.rights = slices.Clone(denyRights[:])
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
	for i := range denyRights {
		s.rights = slices.Delete(slices.Clone(denyRights[:]), i, i+1)
		if g.verify(gateSID, false) == nil || g.ProtectAccount(ctx, gateSID) == nil {
			t.Fatal("accepted missing right", i)
		}
	}
}

func TestDenyRightsAreTheOnesTheSupervisorsTestsGrant(t *testing.T) {
	if !slices.Equal(denyRights[:], wintest.DenyLogon) {
		t.Fatalf("%v != %v", denyRights, wintest.DenyLogon)
	}
	if slices.Contains(denyRights[:], "SeDenyNetworkLogonRight") {
		t.Fatal("the gate's S4U logon is a network logon, which that right refuses")
	}
}
