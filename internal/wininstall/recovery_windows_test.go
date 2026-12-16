package wininstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const gateSID = "S-1-5-21-1-2-3-1002"

type simulatedMachine struct {
	Inventory
	events     []string
	fail       string
	unverified bool
	substitute bool
}

func (m *simulatedMachine) step(name string) error {
	m.events = append(m.events, name)
	if name == m.fail {
		m.fail = ""
		return ErrState
	}
	return nil
}
func (m *simulatedMachine) Inspect(_ context.Context, _ Intent, _ Accounts) (Inventory, error) {
	if m.unverified {
		return Inventory{}, ErrConflict
	}
	return m.Inventory, nil
}
func (m *simulatedMachine) CreateAccount(_ context.Context, id string) error {
	if m.Account.SID != "" {
		return ErrConflict
	}
	m.Account = Account{gateSID, id}
	return m.step("create")
}
func (m *simulatedMachine) ProtectAccount(_ context.Context, sid string) error {
	if sid != m.Account.SID || sid != gateSID {
		return ErrConflict
	}
	return m.step("protect")
}
func (m *simulatedMachine) PrepareGate(_ context.Context, a Accounts) error {
	if a.GateSID != m.Account.SID || !a.valid() {
		return ErrConflict
	}
	m.GateState = true
	return m.step("gate")
}
func (m *simulatedMachine) InstallProgram(context.Context) error {
	if m.Program || !m.GateState {
		return ErrConflict
	}
	m.Program = true
	return m.step("copy")
}
func (m *simulatedMachine) RegisterService(_ context.Context, a Accounts) error {
	if m.Service || !m.Program || a.GateSID != m.Account.SID {
		return ErrConflict
	}
	m.Service = true
	if m.substitute {
		m.Account.SID = "S-1-5-21-1-2-3-1003"
	}
	return m.step("register")
}
func (m *simulatedMachine) StartService(context.Context) error {
	if m.Running || !m.Service {
		return ErrConflict
	}
	m.Running = true
	return m.step("start")
}
func (m *simulatedMachine) StopAndDisable(context.Context) error {
	m.Running = false
	return m.step("stop")
}
func (m *simulatedMachine) RemoveService(context.Context) error {
	if m.Running || !m.Service {
		return ErrConflict
	}
	m.Service = false
	return m.step("unregister")
}
func (m *simulatedMachine) RemoveGate(_ context.Context, sid string) error {
	if m.Service || sid != gateSID || !m.GateState {
		return ErrConflict
	}
	m.GateState = false
	return m.step("state")
}
func (m *simulatedMachine) RemoveProgram(context.Context) error {
	if m.Service || !m.Program {
		return ErrConflict
	}
	m.Program = false
	if m.substitute {
		m.Account.SID = "S-1-5-21-1-2-3-1003"
	}
	return m.step("binary")
}
func (m *simulatedMachine) RemoveAccount(_ context.Context, sid string) error {
	if m.Service || m.Program || m.GateState || sid != gateSID || m.Account.SID != sid {
		return ErrConflict
	}
	m.Account = Account{}
	return m.step("account")
}

func TestInstallResumesAtEveryMachineStep(t *testing.T) {
	order := []string{"create", "protect", "gate", "copy", "register", "start"}
	for _, fail := range append([]string{""}, order...) {
		t.Run(fail, func(t *testing.T) {
			r, p := fixture(t)
			m := &simulatedMachine{fail: fail}
			if fail != "" {
				if r.install(t.Context(), m, p) == nil {
					t.Fatal("ignored interruption")
				}
				intent, _, err := r.Read()
				must(t, err)
				if intent.ID == "" || intent.Phase == "done" {
					t.Fatal("lost interrupted installation")
				}
			}
			must(t, r.install(t.Context(), m, p))
			i, a, err := r.Read()
			must(t, err)
			if i.Phase != "done" || !i.Owns(m.Account) || a.Person != p || !m.Running {
				t.Fatal(i, m)
			}
			if fail == "" && !slices.Equal(order, m.events) {
				t.Fatal(m.events)
			}
			count := len(m.events)
			if !errors.Is(r.install(t.Context(), m, p), ErrConflict) || len(m.events) != count {
				t.Fatal("reinstalled", m.events)
			}
		})
	}
}

func TestUninstallResumesAtEveryMachineStep(t *testing.T) {
	order := []string{"stop", "unregister", "state", "binary", "account"}
	for _, fail := range append([]string{""}, order...) {
		t.Run(fail, func(t *testing.T) {
			r, p := fixture(t)
			m := &simulatedMachine{}
			must(t, r.install(t.Context(), m, p))
			m.events = nil
			m.fail = fail
			if fail != "" {
				if r.uninstall(t.Context(), m) == nil {
					t.Fatal("ignored interruption")
				}
				i, _, err := r.Read()
				must(t, err)
				if i.Phase != "removing" || r.install(t.Context(), m, p) == nil {
					t.Fatal("lost removal intent")
				}
			}
			must(t, r.uninstall(t.Context(), m))
			if fail == "" && !slices.Equal(order, m.events) {
				t.Fatal(m.events)
			}
			m.events = nil
			must(t, r.uninstall(t.Context(), m))
			if len(m.events) != 0 || m.Inventory != (Inventory{}) {
				t.Fatal("repeated a removal")
			}
			i, a, err := r.Read()
			must(t, err)
			if i != (Intent{}) || a != (Accounts{}) {
				t.Fatal("kept records")
			}
		})
	}
}

func TestNeverAdoptWindowsResources(t *testing.T) {
	r, p := fixture(t)
	for _, m := range []*simulatedMachine{
		{unverified: true},
		{Inventory: Inventory{Account: Account{gateSID, "foreign"}}},
		{Inventory: Inventory{GateState: true}},
		{Inventory: Inventory{Program: true}},
		{Inventory: Inventory{Service: true}},
		{Inventory: Inventory{Running: true}},
	} {
		if r.install(t.Context(), m, p) == nil || r.uninstall(t.Context(), m) == nil || len(m.events) != 0 {
			t.Fatal("changed foreign installation", m)
		}
	}
	if _, err := os.Stat(r.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight created state", err)
	}
	m := &simulatedMachine{fail: "create"}
	if r.install(t.Context(), m, p) == nil {
		t.Fatal("expected interruption")
	}
	must(t, r.uninstall(t.Context(), m))
	if !slices.Equal(m.events, []string{"create", "account"}) {
		t.Fatal(m.events)
	}
}

func TestRecheckBeforeStartAndRemoval(t *testing.T) {
	for _, install := range []bool{true, false} {
		r, p := fixture(t)
		m := &simulatedMachine{substitute: install}
		err := r.install(t.Context(), m, p)
		if install {
			if err == nil || slices.Contains(m.events, "start") {
				t.Fatal("started with wrong account")
			}
			continue
		}
		must(t, err)
		m.substitute = true
		if r.uninstall(t.Context(), m) == nil || slices.Contains(m.events, "account") {
			t.Fatal("removed another account")
		}
	}
}

func TestCleanupRemovesOnlyCheckedFiles(t *testing.T) {
	r, p := fixture(t)
	m := &simulatedMachine{fail: "account"}
	must(t, r.install(t.Context(), m, p))
	if r.uninstall(t.Context(), m) == nil {
		t.Fatal("expected interruption")
	}
	path := filepath.Join(r.dir, accountsFile)
	alias := filepath.Join(r.dir, "alias")
	must(t, os.Link(path, alias))
	if r.policy.Remove(r.dir, accountsFile) == nil {
		t.Fatal("removed linked record")
	}
	must(t, os.Remove(alias))
	must(t, r.policy.Remove(r.dir, accountsFile))
	must(t, r.uninstall(t.Context(), m))
	if _, err := os.Stat(filepath.Join(r.dir, intentFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept final intent", err)
	}
}
