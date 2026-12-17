package wininstall

import (
	"context"
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

type Inventory struct {
	Account                                              Account
	GateState, Program, Service, PendingService, Running bool
}

type Provisioner interface {
	Inspect(context.Context, Intent, Accounts) (Inventory, error)
	CreateAccount(context.Context, string) error
	ProtectAccount(context.Context, string) error
	PrepareGate(context.Context, Accounts) error
	InstallProgram(context.Context) error
	RegisterService(context.Context, Accounts) error
	StartService(context.Context) error
	StopAndDisable(context.Context) error
	RemoveService(context.Context) error
	RemoveGate(context.Context, string) error
	RemoveProgram(context.Context) error
	RemoveAccount(context.Context, string) error
}

func Install(ctx context.Context, host Provisioner) error {
	return Exclusive(func() error {
		if host == nil || privcheck.CheckUAC() != nil {
			return ErrAdmin
		}
		person, err := SignedIn()
		if err != nil {
			return err
		}
		if local, ok := host.(*localMachine); ok {
			local.bound = person
		}
		r, err := Machine()
		if err != nil {
			return err
		}
		return r.install(ctx, host, person)
	})
}

func Uninstall(ctx context.Context, host Provisioner) error {
	return Exclusive(func() error {
		if host == nil {
			return ErrState
		}
		r, err := Machine()
		if err != nil {
			return err
		}
		return r.uninstall(ctx, host)
	})
}

func (r Records) inspect(ctx context.Context, h Provisioner) (Intent, Accounts, Inventory, error) {
	i, a, err := r.Read()
	if err != nil {
		return i, a, Inventory{}, err
	}
	v, err := h.Inspect(ctx, i, a)
	if err != nil {
		return i, a, v, err
	}
	if err := checkInventory(i, a, v); err != nil {
		return i, a, v, err
	}
	return i, a, v, ctx.Err()
}

func checkInventory(i Intent, a Accounts, v Inventory) error {
	if v.Account != (Account{}) && !i.Owns(v.Account) {
		return ErrConflict
	}
	if v.GateState && (i.GateSID == "" || (a.GateSID == "" && i.Phase != "removing")) {
		return ErrConflict
	}
	if (v.Service || v.Program) && (i.GateSID == "" || (i.Phase != "prepared" && i.Phase != "done" && i.Phase != "removing")) {
		return ErrConflict
	}
	if v.Running && !v.Service {
		return ErrConflict
	}
	if v.Service && (!v.Program || !v.GateState) {
		return ErrConflict
	}
	if v.PendingService && (!v.Service || v.Running || i.Phase == "done") {
		return ErrConflict
	}
	if (i.Phase == "prepared" || i.Phase == "done") && !v.GateState {
		return ErrConflict
	}
	if i.Phase == "done" && !v.Service {
		return ErrConflict
	}
	return nil
}

func (r Records) prepared(account Account, person Person) error {
	i, a, err := r.Read()
	if err != nil {
		return err
	}
	if i.Phase != "recorded" || !i.Owns(account) || !a.valid() || a.Person != person {
		return ErrConflict
	}
	i.Phase = "prepared"
	return r.save(intentFile, i, true)
}

func (r Records) install(ctx context.Context, h Provisioner, person Person) error {
	i, a, v, err := r.inspect(ctx, h)
	if err != nil {
		return err
	}
	if i.Phase == "done" || i.Phase == "removing" || (a.GateSID != "" && a.Person != person) {
		return ErrConflict
	}
	if i.GateSID != "" && v.Account.SID == "" {
		return ErrConflict
	}
	if i.ID == "" {
		i, err = r.Begin()
		if err != nil {
			return err
		}
	}
	if v.Account.SID == "" {
		if err := h.CreateAccount(ctx, i.ID); err != nil {
			return err
		}
		after, _, created, err := r.inspect(ctx, h)
		if err != nil || after != i || !i.Owns(created.Account) {
			return ErrConflict
		}
		v = created
	}
	if i.Phase != "prepared" {
		if err := r.Record(v.Account, person); err != nil {
			return err
		}
		a = Accounts{Person: person, GateSID: v.Account.SID}
		if err := h.ProtectAccount(ctx, a.GateSID); err != nil {
			return err
		}
		if err := h.PrepareGate(ctx, a); err != nil {
			return err
		}
		if err := r.prepared(v.Account, person); err != nil {
			return err
		}
	}
	if !v.Program {
		if err := h.InstallProgram(ctx); err != nil {
			return err
		}
	}
	if !v.Service || v.PendingService {
		if err := h.RegisterService(ctx, a); err != nil {
			return err
		}
	}
	check, bound, staged, err := r.inspect(ctx, h)
	if err != nil || check.ID != i.ID || check.Phase != "prepared" || bound != a || staged.Account.SID != a.GateSID || !staged.Program || !staged.Service || staged.PendingService || !staged.GateState {
		return ErrState
	}
	if !staged.Running {
		if err := h.StartService(ctx); err != nil {
			return err
		}
	}
	final, accounts, ready, err := r.inspect(ctx, h)
	if err != nil || final.ID != i.ID || accounts != a || !ready.GateState || !ready.Program || !ready.Running {
		return ErrState
	}
	return r.Complete(ready.Account, person)
}

func (r Records) uninstall(ctx context.Context, h Provisioner) error {
	i, _, v, err := r.inspect(ctx, h)
	if err != nil {
		return err
	}
	if i.ID == "" {
		return r.removeDir()
	}
	if i.Phase != "removing" {
		if i.Phase == "account" {
			i.GateSID = v.Account.SID
		}
		i.Phase = "removing"
		if err := r.save(intentFile, i, true); err != nil {
			return err
		}
	}
	if v.Service {
		if err := h.StopAndDisable(ctx); err != nil {
			return err
		}
		if err := h.RemoveService(ctx); err != nil {
			return err
		}
	}
	if v.GateState {
		if err := h.RemoveGate(ctx, i.GateSID); err != nil {
			return err
		}
	}
	if v.Program {
		if err := h.RemoveProgram(ctx); err != nil {
			return err
		}
	}
	current, _, left, err := r.inspect(ctx, h)
	if err != nil || current != i || left.Program || left.GateState || left.Service {
		return ErrConflict
	}
	if left.Account.SID != "" {
		if err := h.RemoveAccount(ctx, i.GateSID); err != nil {
			return err
		}
	}
	current, _, left, err = r.inspect(ctx, h)
	if err != nil || current != i || left != (Inventory{}) {
		return ErrConflict
	}
	if err := r.policy.Remove(r.dir, accountsFile); err != nil {
		return err
	}
	if err := r.policy.Remove(r.dir, intentFile); err != nil {
		return err
	}
	return r.removeDir()
}

func (r Records) removeDir() error {
	err := r.policy.RemoveDir(filepath.Dir(r.dir), filepath.Base(r.dir))
	if err == nil || absent(err) {
		return nil
	}
	if errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		return ErrConflict
	}
	return ErrState
}
