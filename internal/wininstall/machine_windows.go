package wininstall

import (
	"context"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

// InstallLocal and UninstallLocal are the only entry points to the native
// operations. They go through the same terminal check and exclusive lock as
// the recovery engine. No command dispatches to them yet.
func InstallLocal(ctx context.Context) error {
	return Install(ctx, nativeMachine(false))
}

func UninstallLocal(ctx context.Context) error {
	return Uninstall(ctx, nativeMachine(true))
}

type serviceOperations interface {
	inspect(bool) (serviceInventory, error)
	register(context.Context) error
	start(context.Context) error
	stop(context.Context) error
	remove(context.Context) error
}

func installationPerson() (Person, error) {
	if privcheck.CheckUAC() != nil {
		return Person{}, ErrAdmin
	}
	return SignedIn()
}

func nativeMachine(removing bool) *localMachine {
	return &localMachine{
		removing: removing,
		terminal: func() error {
			if supportedOS(windows.RtlGetVersion()) != nil {
				return ErrState
			}
			return Terminal()
		},
		signedIn: installationPerson,
		records:  Machine, files: installedFiles, gate: localGate(),
		service:    func(reg registration) serviceOperations { return reg },
		pipeAbsent: noControlPipe,
	}
}

type localMachine struct {
	terminal   func() error
	signedIn   func() (Person, error)
	records    func() (Records, error)
	files      func() (programFiles, error)
	gate       gateOperations
	service    func(registration) serviceOperations
	pipeAbsent func() error

	removing bool
	bound    Person
	id       string
}

var _ Provisioner = (*localMachine)(nil)

type machineState struct {
	records   Records
	files     programFiles
	service   serviceOperations
	intent    Intent
	accounts  Accounts
	inventory Inventory
}

// Keep the terminal's user and the installation fixed across every platform
// call. Removal only needs an elevated administrator, even if the original
// person can no longer sign in.
func (m *localMachine) authorize(i Intent, a Accounts) error {
	if err := m.terminal(); err != nil {
		return err
	}
	if m.id != "" && m.id != i.ID {
		return ErrConflict
	}
	if !m.removing {
		person, err := m.signedIn()
		if err != nil || (m.bound != (Person{}) && m.bound != person) || (a.GateSID != "" && a.Person != person) {
			return ErrIdentity
		}
		m.bound = person
	}
	m.id = i.ID
	return nil
}

func (g gateOperations) inventory(i Intent) (Account, bool, error) {
	a, flags, err := g.account()
	if err != nil {
		return Account{}, false, err
	}
	hidden, err := g.hidden()
	if err != nil {
		return Account{}, false, err
	}
	if a == (Account{}) {
		if hidden || (i.GateSID != "" && i.Phase != "removing") {
			return Account{}, false, ErrConflict
		}
		return a, false, nil
	}
	if !i.Owns(a) || flags&^(disabled|1) != gateFlags {
		return Account{}, false, ErrConflict
	}
	if flags&disabled == 0 {
		if !hidden || i.Phase == "account" || g.verify(a.SID, false) != nil {
			return Account{}, false, ErrConflict
		}
		return a, true, nil
	}
	if i.Phase == "prepared" || i.Phase == "done" {
		return Account{}, false, ErrConflict
	}
	rights, err := g.rights(a.SID)
	if err != nil {
		return Account{}, false, err
	}
	if _, err := protection(rights); err != nil {
		return Account{}, false, err
	}
	groups, err := g.groups()
	if err != nil || len(groups) > 1 || (len(groups) == 1 && !g.defaultGroup(groups[0])) {
		return Account{}, false, ErrConflict
	}
	return a, false, nil
}

func (m *localMachine) state(ctx context.Context) (machineState, error) {
	var state machineState
	if err := ctx.Err(); err != nil {
		return state, err
	}
	r, err := m.records()
	if err != nil {
		return state, err
	}
	i, a, err := r.Read()
	if err != nil {
		return state, err
	}
	if err := m.authorize(i, a); err != nil {
		return state, err
	}
	b, err := m.files()
	if err != nil {
		return state, err
	}
	reg := registration{i, filepath.Join(b.directory(), live)}
	state = machineState{records: r, files: b, service: m.service(reg), intent: i, accounts: a}
	v := &state.inventory
	account, protected, err := m.gate.inventory(i)
	if err != nil {
		return state, err
	}
	v.Account = account
	v.GateState, _, err = r.gateState(i.GateSID)
	if err != nil {
		return state, err
	}
	v.Program, err = b.inspect()
	if err != nil {
		return state, err
	}
	if !v.Program && !m.removing {
		if _, err := digest(b.source, b.admin); err != nil {
			return state, ErrConflict
		}
	}
	s, err := state.service.inspect(!m.removing || m.pipeAbsent() != nil)
	if err != nil {
		return state, err
	}
	v.Service, v.PendingService, v.Running = s.present, s.staged, s.running
	if err := checkInventory(i, a, *v); err != nil {
		return state, err
	}
	if (v.Service || v.GateState || v.Program) && !protected {
		return state, ErrConflict
	}
	return state, ctx.Err()
}

func (m *localMachine) Inspect(ctx context.Context, i Intent, a Accounts) (Inventory, error) {
	s, err := m.state(ctx)
	if err != nil {
		return Inventory{}, err
	}
	if i != s.intent || a != s.accounts {
		return Inventory{}, ErrConflict
	}
	return s.inventory, nil
}

func (m *localMachine) before(ctx context.Context, phase string) (machineState, error) {
	s, err := m.state(ctx)
	if err != nil {
		return s, err
	}
	if s.intent.Phase != phase || m.removing != (phase == "removing") {
		return s, ErrConflict
	}
	return s, nil
}

func (m *localMachine) CreateAccount(ctx context.Context, id string) error {
	s, err := m.before(ctx, "account")
	if err != nil {
		return err
	}
	if id != s.intent.ID || s.inventory.Account != (Account{}) {
		return ErrConflict
	}
	return m.gate.CreateAccount(ctx, id)
}

func (m *localMachine) ProtectAccount(ctx context.Context, sid string) error {
	s, err := m.before(ctx, "recorded")
	if err != nil {
		return err
	}
	if sid != s.accounts.GateSID {
		return ErrConflict
	}
	return m.gate.ProtectAccount(ctx, sid)
}

func (m *localMachine) PrepareGate(ctx context.Context, a Accounts) error {
	s, err := m.before(ctx, "recorded")
	if err != nil {
		return err
	}
	if a != s.accounts || m.gate.verify(a.GateSID, false) != nil {
		return ErrConflict
	}
	return s.records.prepareGate(ctx, a)
}

func (m *localMachine) InstallProgram(ctx context.Context) error {
	s, err := m.before(ctx, "prepared")
	if err != nil {
		return err
	}
	if s.inventory.Program || s.inventory.Service {
		return ErrConflict
	}
	return s.files.install(ctx)
}

func (m *localMachine) RegisterService(ctx context.Context, a Accounts) error {
	s, err := m.before(ctx, "prepared")
	if err != nil {
		return err
	}
	if a != s.accounts || !s.inventory.Program || (s.inventory.Service && !s.inventory.PendingService) {
		return ErrConflict
	}
	return s.service.register(ctx)
}

func (m *localMachine) StartService(ctx context.Context) error {
	s, err := m.before(ctx, "prepared")
	if err != nil {
		return err
	}
	if !s.inventory.Service || s.inventory.PendingService || s.inventory.Running {
		return ErrConflict
	}
	return s.service.start(ctx)
}

func (m *localMachine) StopAndDisable(ctx context.Context) error {
	s, err := m.before(ctx, "removing")
	if err != nil {
		return err
	}
	if !s.inventory.Service {
		return ErrConflict
	}
	return s.service.stop(ctx)
}

func (m *localMachine) RemoveService(ctx context.Context) error {
	s, err := m.before(ctx, "removing")
	if err != nil {
		return err
	}
	if !s.inventory.Service || s.inventory.Running {
		return ErrConflict
	}
	return s.service.remove(ctx)
}

func (m *localMachine) RemoveGate(ctx context.Context, sid string) error {
	s, err := m.before(ctx, "removing")
	if err != nil {
		return err
	}
	if s.inventory.Service || !s.inventory.GateState || s.intent.GateSID != sid {
		return ErrConflict
	}
	return s.records.removeGate(ctx, sid)
}

func (m *localMachine) RemoveProgram(ctx context.Context) error {
	s, err := m.before(ctx, "removing")
	if err != nil {
		return err
	}
	if s.inventory.Service || s.inventory.GateState || !s.inventory.Program {
		return ErrConflict
	}
	return s.files.remove(ctx)
}

func (m *localMachine) RemoveAccount(ctx context.Context, sid string) error {
	s, err := m.before(ctx, "removing")
	if err != nil {
		return err
	}
	if s.inventory.Service || s.inventory.Program || s.inventory.GateState || sid != s.intent.GateSID {
		return ErrConflict
	}
	return m.gate.RemoveAccount(ctx, sid)
}
