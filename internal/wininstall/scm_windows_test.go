package wininstall

import (
	"context"
	"errors"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func newRegistration() (registration, serviceSnapshot) {
	r := registration{Intent{recoveryID, GateName, "prepared", gateSID}, `C:\Program Files\taskto\node\taskto.exe`}
	return r, serviceSnapshot{config: mgr.Config{
		DisplayName: r.display(true), ServiceType: windows.SERVICE_WIN32_OWN_PROCESS,
		StartType: mgr.StartDisabled, ErrorControl: mgr.ErrorNormal, ServiceStartName: "LocalSystem",
		BinaryPathName: `"C:\Program Files\taskto\node\taskto.exe" node supervise`,
	}, status: svc.Status{State: svc.Stopped}}
}

func registered() (registration, serviceSnapshot) {
	r, s := newRegistration()
	s.secure = true
	s.actions = restartActions()
	s.reset = 86400
	s.source = registeredSource
	s.config.DisplayName = r.display(false)
	s.config.StartType = mgr.StartAutomatic
	return r, s
}

func TestRegisterAfterEachInterruption(t *testing.T) {
	for _, stop := range []string{"secure", "recovery", "source", "commit"} {
		t.Run(stop, func(t *testing.T) {
			r, s := newRegistration()
			var steps []string
			step := func(name string) error {
				steps = append(steps, name)
				if stop == name {
					return ErrState
				}
				return nil
			}
			ops := registrationSteps{
				inspect:  func() (serviceSnapshot, bool, error) { staged, err := r.validate(s); return s, staged, err },
				secure:   func() error { s.secure = true; return step("secure") },
				recovery: func() error { s.actions = restartActions(); s.reset = 86400; return step("recovery") },
				source: func() error {
					if s.source == registeredSource {
						return nil
					}
					s.source = registeredSource
					return step("source")
				},
				commit: func() error {
					s.config.DisplayName = r.display(false)
					s.config.StartType = mgr.StartAutomatic
					return step("commit")
				},
			}
			if err := ops.finish(t.Context()); !errors.Is(err, ErrState) {
				t.Fatal("ignored interruption", err)
			}
			staged, err := r.validate(s)
			must(t, err)
			if staged {
				must(t, ops.finish(t.Context()))
			}
			if !slices.Equal(steps, []string{"secure", "recovery", "source", "commit"}) {
				t.Fatal(steps)
			}
			r.intent.Phase = "done"
			if staged, err := r.validate(s); staged || err != nil {
				t.Fatal("incomplete registration", err)
			}
		})
	}
}

func TestServiceOwnershipAndPartialState(t *testing.T) {
	r, complete := registered()
	for _, change := range []func(*serviceSnapshot){
		func(s *serviceSnapshot) { s.config.DisplayName = GateName },
		func(s *serviceSnapshot) { s.config.DisplayName = r.display(true) },
		func(s *serviceSnapshot) { s.config.StartType = mgr.StartDisabled },
		func(s *serviceSnapshot) { s.config.BinaryPathName += " other" },
		func(s *serviceSnapshot) { s.config.Description = "other" },
		func(s *serviceSnapshot) { s.secure = false },
		func(s *serviceSnapshot) { s.actions = nil },
		func(s *serviceSnapshot) { s.reset = 0 },
		func(s *serviceSnapshot) { s.source = noSource },
		func(s *serviceSnapshot) { s.source = stagingSource },
		func(s *serviceSnapshot) { s.status.State = svc.Running },
		func(s *serviceSnapshot) { s.status.State = svc.StopPending },
	} {
		s := complete
		change(&s)
		if _, err := r.validate(s); err == nil {
			t.Fatal("accepted changed service", s)
		}
	}
	r.intent.Phase = "removing"
	complete.config.StartType = mgr.StartDisabled
	complete.source = noSource
	_, err := r.validate(complete)
	must(t, err)
	complete.status = svc.Status{State: svc.Running, ProcessId: 123}
	if _, err := r.validate(complete); err == nil {
		t.Fatal("missing source while running")
	}
	r, s := newRegistration()
	s.source = registeredSource
	if _, err := r.validate(s); err == nil {
		t.Fatal("skipped protection")
	}
	r.intent.Phase = "done"
	s.source = noSource
	if _, err := r.validate(s); err == nil {
		t.Fatal("accepted unfinished service")
	}
}

func TestServiceCreationPermissions(t *testing.T) {
	for spec, ok := range map[string]bool{
		"O:BAD:(A;;0xf01ff;;;BA)(A;;0x2008d;;;AU)": true,
		"O:WDD:(A;;0xf01ff;;;BA)":                  false,
		"O:BAD:(A;;0xf01ff;;;BA)(A;;WP;;;AU)":      false,
		"O:BAD:(A;;0xf01ff;;;BA)(A;;WD;;;WD)":      false,
	} {
		sd, err := windows.SecurityDescriptorFromString(spec)
		must(t, err)
		if initialServiceAccess(sd) != ok {
			t.Fatal(spec)
		}
	}
}

func TestReadOnlyServiceInventory(t *testing.T) {
	// The hosted runner has no paired computer service. Use only query handles.
	h, err := openService(0)
	must(t, err)
	if h != nil {
		defer h.Close()
		t.Skip("service already exists")
	}
	if source, err := eventSource(""); err != nil || source != noSource {
		t.Fatal("event source", err)
	}
	must(t, noControlPipe())
}

func TestServiceCancellationBeforeSCM(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := registration{}
	for _, fn := range []func(context.Context) error{r.register, r.start, r.stop, r.remove} {
		if err := fn(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
