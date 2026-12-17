package wininstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

func TestInstallationDiagnostics(t *testing.T) {
	for _, tc := range []struct{ phase, line string }{
		{"", "failed install-missing"},
		{"account", "failed install-account"},
		{"recorded", "failed install-recorded"},
		{"prepared", "failed install-prepared"},
		{"removing", "failed uninstall-pending"},
		{"done", "ok install-complete"},
		{"untrusted text", "failed install-invalid"},
	} {
		called := false
		c := checks{phase: func() (string, error) { called = true; return tc.phase, nil }}
		var out strings.Builder
		must(t, c.report(&out))
		if called || !strings.Contains(out.String(), "needs-admin installation\n") {
			t.Fatal(out.String())
		}
		out.Reset()
		c.admin = true
		err := c.report(&out)
		if !called || !strings.Contains(out.String(), tc.line+"\n") || (err == nil) != (tc.phase == "done") || strings.Contains(out.String(), "untrusted text") {
			t.Fatal(out.String())
		}
	}
	if code, result := phaseResult("done", ErrState); code != "install-invalid" || result != "failed" {
		t.Fatal(code, result)
	}
}

func TestAccountInventoryRequiresProtection(t *testing.T) {
	ctx := t.Context()
	var s sam
	g := s.ops()
	i := Intent{ID: recoveryID, Name: GateName, Phase: "account"}
	must(t, g.CreateAccount(ctx, i.ID))
	if a, ready, err := g.inventory(i); err != nil || ready || !i.Owns(a) {
		t.Fatal("new account", err)
	}
	s.groups = []string{"Administrators"}
	if _, _, err := g.inventory(i); err == nil {
		t.Fatal("accepted admin")
	}
	s.groups = nil
	i.Phase, i.GateSID = "recorded", gateSID
	must(t, g.ProtectAccount(ctx, gateSID))
	i.Phase = "prepared"
	if _, ready, err := g.inventory(i); err != nil || !ready {
		t.Fatal("protected account", err)
	}
	s.hidden = false
	if _, _, err := g.inventory(i); err == nil {
		t.Fatal("accepted visible account")
	}
	s.hidden = true
	s.flags |= disabled
	if _, _, err := g.inventory(i); err == nil {
		t.Fatal("accepted disabled account for start")
	}
	i.Phase = "removing"
	if _, ready, err := g.inventory(i); err != nil || ready {
		t.Fatal("interrupted account removal", err)
	}
	s.a = Account{}
	if _, _, err := g.inventory(i); err == nil {
		t.Fatal("orphan hidden value")
	}
	s.hidden = false
	if _, ready, err := g.inventory(i); err != nil || ready {
		t.Fatal("after deletion", err)
	}
}

type unfinished struct{ *simulatedMachine }

func (m unfinished) RegisterService(ctx context.Context, a Accounts) error {
	if !m.PendingService {
		return ErrConflict
	}
	m.PendingService = false
	m.Service = false
	return m.simulatedMachine.RegisterService(ctx, a)
}
func (m unfinished) RemoveService(ctx context.Context) error {
	m.PendingService = false
	return m.simulatedMachine.RemoveService(ctx)
}

func TestResumeOrRemoveStagedService(t *testing.T) {
	for _, remove := range []bool{false, true} {
		r, p := fixture(t)
		m := &simulatedMachine{fail: "register"}
		if r.install(t.Context(), m, p) == nil {
			t.Fatal("interruption ignored")
		}
		m.PendingService = true
		m.events = nil
		if remove {
			must(t, r.uninstall(t.Context(), unfinished{m}))
			if !slices.Equal(m.events, []string{"stop", "unregister", "state", "binary", "account"}) {
				t.Fatal(m.events)
			}
		} else {
			must(t, r.install(t.Context(), unfinished{m}, p))
			if !slices.Equal(m.events, []string{"register", "start"}) {
				t.Fatal(m.events)
			}
		}
	}
}

func TestRefuseInconsistentInventoryBeforeRemoval(t *testing.T) {
	for _, change := range []func(*simulatedMachine){
		func(m *simulatedMachine) { m.Program = false },
		func(m *simulatedMachine) { m.GateState = false },
		func(m *simulatedMachine) { m.PendingService = true; m.Running = false },
		func(m *simulatedMachine) { m.Service = false; m.Running = false },
	} {
		r, p := fixture(t)
		m := &simulatedMachine{}
		must(t, r.install(t.Context(), m, p))
		m.events = nil
		change(m)
		if r.uninstall(t.Context(), m) == nil || len(m.events) != 0 {
			t.Fatal("changed incomplete installation", m.events)
		}
		i, _, err := r.Read()
		must(t, err)
		if i.Phase != "done" {
			t.Fatal(i.Phase)
		}
	}
}

func TestLocalCancellationBeforeMachineAccess(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var m localMachine
	if _, err := m.Inspect(ctx, Intent{}, Accounts{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context) error{m.InstallProgram, m.StartService, m.StopAndDisable, m.RemoveService, m.RemoveProgram} {
		if err := fn(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for _, fn := range []func(context.Context, string) error{m.CreateAccount, m.ProtectAccount, m.RemoveGate, m.RemoveAccount} {
		if err := fn(ctx, ""); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for _, fn := range []func(context.Context, Accounts) error{m.PrepareGate, m.RegisterService} {
		if err := fn(ctx, Accounts{}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

type fixtureSCM struct {
	serviceInventory
	disabled, foreignPipe bool
	steps                 []string
	fail                  string
}

func (s *fixtureSCM) step(name string) error {
	s.steps = append(s.steps, name)
	if s.fail == name {
		s.fail = ""
		return ErrState
	}
	return nil
}
func (s *fixtureSCM) inspect(probe bool) (serviceInventory, error) {
	if s.foreignPipe && (!s.running || probe) {
		return serviceInventory{}, ErrConflict
	}
	return s.serviceInventory, nil
}
func (s *fixtureSCM) register(context.Context) error {
	if s.present && !s.staged {
		return ErrConflict
	}
	s.present = true
	s.staged = true
	if err := s.step("stage"); err != nil {
		return err
	}
	s.staged = false
	return s.step("register")
}
func (s *fixtureSCM) start(context.Context) error {
	if !s.present || s.staged || s.disabled || s.running {
		return ErrConflict
	}
	s.running = true
	return s.step("start")
}
func (s *fixtureSCM) stop(context.Context) error {
	if !s.present {
		return ErrConflict
	}
	s.disabled = true
	s.running = false
	return s.step("stop")
}
func (s *fixtureSCM) remove(context.Context) error {
	if !s.disabled || s.running {
		return ErrConflict
	}
	s.serviceInventory = serviceInventory{}
	return s.step("remove")
}

func TestLocalProvisionerWithFixtures(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("requires elevated Windows runner")
	}
	for _, fail := range []string{"create", "deny", "stage", "register", "start", "stop", "remove", "revoke"} {
		t.Run(fail, func(t *testing.T) {
			r, p := fixture(t)
			root := filepath.Dir(r.dir)
			r.parent = filepath.Join(root, "data")
			r.dir = filepath.Join(r.parent, "node")
			sid := r.policy.Owner.String()
			if !validSID(sid) {
				t.Skip("requires local or domain user SID")
			}
			b := programFiles{root: filepath.Join(root, "programs"), admin: r.policy.Owner}
			b.source = filepath.Join(b.root, "source.exe")
			must(t, r.policy.EnsureDir(b.root))
			must(t, r.policy.WriteNew(b.root, "source.exe", []byte("fixture")))
			user := sam{fail: fail}
			g := user.ops()
			create := g.add
			g.add = func(id string) error {
				err := create(id)
				user.a.SID = sid
				user.groups = nil
				return err
			}
			scm := fixtureSCM{fail: fail}
			person := p
			host := func(removing bool) *localMachine {
				return &localMachine{
					removing: removing,
					terminal: func() error { return nil },
					signedIn: func() (Person, error) { return person, nil },
					records:  func() (Records, error) { return r, nil },
					files:    func() (programFiles, error) { return b, nil },
					gate:     g,
					service: func(reg registration) serviceOperations {
						if reg.program != filepath.Join(b.directory(), live) {
							t.Fatal("unexpected image")
						}
						return &scm
					},
					pipeAbsent: func() error {
						if scm.foreignPipe {
							return ErrConflict
						}
						return nil
					},
				}
			}
			ctx := t.Context()
			scm.foreignPipe = true
			if r.install(ctx, host(false), p) == nil || len(user.steps) != 0 {
				t.Fatal("accepted foreign control pipe")
			}
			scm.foreignPipe = false
			if fail != "stop" && fail != "remove" && fail != "revoke" {
				if r.install(ctx, host(false), p) == nil {
					t.Fatal("ignored interrupted install")
				}
			}
			must(t, r.install(ctx, host(false), p))
			if !scm.running || !user.hidden {
				t.Fatal("incomplete setup")
			}
			staging, err := b.open(false)
			must(t, err)
			must(t, staging.Stage(next, strings.NewReader("interrupted")))
			must(t, staging.Stage(backup, strings.NewReader("interrupted")))
			staging.Close()
			if r.install(ctx, host(false), p) == nil {
				t.Fatal("reinstalled")
			}
			scm.foreignPipe = true
			if r.uninstall(ctx, host(true)) == nil || scm.disabled {
				t.Fatal("stopped a service with a foreign pipe")
			}
			scm.foreignPipe = false
			if fail == "stop" || fail == "remove" || fail == "revoke" {
				if r.uninstall(ctx, host(true)) == nil {
					t.Fatal("ignored interrupted removal")
				}
			}
			must(t, r.uninstall(ctx, host(true)))
			must(t, r.uninstall(ctx, host(true)))
			i, a, err := r.Read()
			must(t, err)
			if i != (Intent{}) || a != (Accounts{}) || scm.present || user.a != (Account{}) || user.hidden {
				t.Fatal("left resources")
			}
			if ok, err := b.inspect(); ok || err != nil {
				t.Fatal("left installed program", err)
			}
			if _, err := os.Stat(r.dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("kept the records' directory", err)
			}
			must(t, r.uninstall(ctx, host(true)))
		})
	}
}

func TestPinSignedInPerson(t *testing.T) {
	_, person := fixture(t)
	current := person
	m := localMachine{terminal: func() error { return nil }, signedIn: func() (Person, error) { return current, nil }}
	i := Intent{ID: recoveryID}
	must(t, m.authorize(i, Accounts{}))
	current.Profile.Creation.LowDateTime++
	if !errors.Is(m.authorize(i, Accounts{}), ErrIdentity) {
		t.Fatal("accepted profile replacement")
	}
	current = person
	current.SID = gateSID
	if !errors.Is(m.authorize(i, Accounts{}), ErrIdentity) {
		t.Fatal("accepted different person")
	}
	current = person
	i.ID = "different"
	if !errors.Is(m.authorize(i, Accounts{}), ErrConflict) {
		t.Fatal("accepted different intent")
	}
}
