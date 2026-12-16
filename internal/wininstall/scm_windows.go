package wininstall

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceRead = windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS | windows.READ_CONTROL

type registration struct {
	intent  Intent
	program string
}

type serviceSnapshot struct {
	config  mgr.Config
	status  svc.Status
	secure  bool
	actions []mgr.RecoveryAction
	reset   uint32
	source  sourceState
}

func (r registration) display(staging bool) string {
	if staging {
		return GateName + " setup " + r.intent.ID
	}
	return GateName + " " + r.intent.ID
}

// The display name and disabled start are written in CreateService itself.
// One ChangeServiceConfig switches the name and start type together at commit.
func (r registration) validate(s serviceSnapshot) (bool, error) {
	i := r.intent
	if !i.valid() || i.GateSID == "" || (i.Phase != "prepared" && i.Phase != "done" && i.Phase != "removing") {
		return false, ErrConflict
	}
	c := s.config
	staged := c.DisplayName == r.display(true)
	if !staged && c.DisplayName != r.display(false) {
		return false, ErrConflict
	}
	disabled := c.StartType == mgr.StartDisabled
	if disabled && (staged || i.Phase == "removing") {
		c.StartType = mgr.StartAutomatic
	}
	if !serviceConfig(c, r.program) || c.Description != "" || c.TagId != 0 {
		return false, ErrConflict
	}
	if s.status.State != svc.Stopped && (s.status.State != svc.Running || s.status.ProcessId == 0) {
		return false, ErrConflict
	}
	restart := slices.Equal(s.actions, restartActions()) && s.reset == 86400
	if staged {
		if !disabled || s.status.State != svc.Stopped || i.Phase == "done" || (!restart && (len(s.actions) != 0 || s.reset != 0)) {
			return false, ErrConflict
		}
		// Security is applied first. Only an initial stopped, disabled service
		// may still have SCM's default descriptor.
		if (!s.secure && (restart || s.source != noSource)) || (!restart && s.source != noSource) {
			return false, ErrConflict
		}
		return true, nil
	}
	if !restart || !s.secure {
		return false, ErrConflict
	}
	removedSource := i.Phase == "removing" && disabled && s.status.State == svc.Stopped && s.source == noSource
	if s.source != registeredSource && !removedSource {
		return false, ErrConflict
	}
	return false, nil
}

func readService(h *mgr.Service) (serviceSnapshot, error) {
	var s serviceSnapshot
	var err error
	if s.config, err = h.Config(); err != nil {
		return s, ErrConflict
	}
	if s.status, err = h.Query(); err != nil {
		return s, ErrConflict
	}
	sd, err := windows.GetSecurityInfo(h.Handle, windows.SE_SERVICE, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return s, ErrConflict
	}
	s.secure = serviceAccess(sd)
	if !s.secure && !initialServiceAccess(sd) {
		return s, ErrConflict
	}
	// A service trigger can start the service outside the configured start policy.
	var info struct {
		_    [0]uint64
		data [64]byte
	}
	var needed uint32
	if windows.QueryServiceConfig2(h.Handle, windows.SERVICE_CONFIG_TRIGGER_INFO, &info.data[0], uint32(len(info.data)), &needed) != nil || binary.LittleEndian.Uint32(info.data[:]) != 0 {
		return s, ErrConflict
	}
	if s.actions, err = h.RecoveryActions(); err != nil {
		return s, ErrConflict
	}
	if s.reset, err = h.ResetPeriod(); err != nil {
		return s, ErrConflict
	}
	if command, err := h.RecoveryCommand(); err != nil || command != "" {
		return s, ErrConflict
	}
	if message, err := h.RebootMessage(); err != nil || message != "" {
		return s, ErrConflict
	}
	if flag, err := h.RecoveryActionsOnNonCrashFailures(); err != nil || flag {
		return s, ErrConflict
	}
	return s, nil
}

func (r registration) snapshot(h *mgr.Service) (serviceSnapshot, bool, error) {
	s, err := readService(h)
	if err != nil {
		return s, false, err
	}
	s.source, err = eventSource(r.intent.ID)
	if err != nil {
		return s, false, err
	}
	staged, err := r.validate(s)
	return s, staged, err
}

func openService(extra uint32) (*mgr.Service, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, ErrState
	}
	defer func() { _ = windows.CloseServiceHandle(m) }()
	h, err := windows.OpenService(m, windows.StringToUTF16Ptr(GateName), serviceRead|extra)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrConflict
	}
	return &mgr.Service{Name: GateName, Handle: h}, nil
}

func (r registration) create() (*mgr.Service, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CREATE_SERVICE)
	if err != nil {
		return nil, ErrState
	}
	defer func() { _ = windows.CloseServiceHandle(m) }()
	path := windows.ComposeCommandLine([]string{r.program, "node", "supervise"})
	h, err := windows.CreateService(m, windows.StringToUTF16Ptr(GateName), windows.StringToUTF16Ptr(r.display(true)), configureAccess|serviceRead,
		windows.SERVICE_WIN32_OWN_PROCESS, mgr.StartDisabled, mgr.ErrorNormal, windows.StringToUTF16Ptr(path), nil, nil, nil, nil, nil)
	if err != nil {
		return nil, ErrConflict
	}
	return &mgr.Service{Name: GateName, Handle: h}, nil
}

const configureAccess = windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_START | windows.WRITE_DAC | windows.WRITE_OWNER

func protectService(h *mgr.Service) error {
	sd, err := windows.SecurityDescriptorFromString("O:BA" + serviceDACL)
	if err != nil {
		return ErrState
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return ErrState
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return ErrState
	}
	const mask = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	return windows.SetSecurityInfo(h.Handle, windows.SE_SERVICE, mask, owner, nil, acl, nil)
}

func startType(h *mgr.Service, start uint32, name *uint16) error {
	return windows.ChangeServiceConfig(h.Handle, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, name)
}

func (r registration) register(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.intent.Phase != "prepared" || !r.intent.valid() {
		return ErrState
	}
	h, err := openService(configureAccess)
	if err != nil {
		return err
	}
	if h == nil {
		if source, err := eventSource(r.intent.ID); err != nil || source != noSource {
			return ErrConflict
		}
		h, err = r.create()
		if err != nil {
			return err
		}
	}
	defer h.Close()
	return (registrationSteps{
		inspect:  func() (serviceSnapshot, bool, error) { return r.snapshot(h) },
		secure:   func() error { return protectService(h) },
		recovery: func() error { return h.SetRecoveryActions(restartActions(), 86400) },
		source:   func() error { return registerSource(r.intent.ID) },
		commit:   func() error { return startType(h, mgr.StartAutomatic, windows.StringToUTF16Ptr(r.display(false))) },
	}).finish(ctx)
}

type registrationSteps struct {
	inspect                          func() (serviceSnapshot, bool, error)
	secure, recovery, source, commit func() error
}

func (ops registrationSteps) finish(ctx context.Context) error {
	s, staged, err := ops.inspect()
	if err != nil || !staged {
		return ErrConflict
	}
	if !s.secure {
		if err := ops.secure(); err != nil {
			return err
		}
	}
	if len(s.actions) == 0 {
		if err := ops.recovery(); err != nil {
			return err
		}
	}
	if err := ops.source(); err != nil {
		return err
	}
	s, staged, err = ops.inspect()
	if err != nil || !staged || !s.secure || s.source != registeredSource {
		return ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ops.commit(); err != nil {
		return err
	}
	_, staged, err = ops.inspect()
	if err != nil || staged {
		return ErrConflict
	}
	return nil
}

func (r registration) start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := openService(windows.SERVICE_START)
	if err != nil || h == nil {
		return ErrConflict
	}
	defer h.Close()
	if _, staged, err := r.snapshot(h); err != nil || staged || r.intent.Phase != "prepared" {
		return ErrConflict
	}
	return switchService(ctx, service{h}, true)
}

func (r registration) stop(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := openService(windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_STOP)
	if err != nil || h == nil {
		return ErrConflict
	}
	defer h.Close()
	s, _, err := r.snapshot(h)
	if err != nil || r.intent.Phase != "removing" {
		return ErrConflict
	}
	if s.status.State == svc.Running {
		if err := checkSupervisor(h, r.program, s.status.ProcessId, false); err != nil {
			return err
		}
	}
	if s.config.StartType != mgr.StartDisabled {
		if err := startType(h, mgr.StartDisabled, nil); err != nil {
			return err
		}
	}
	return switchService(ctx, service{h}, false)
}

func (r registration) remove(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, err := openService(windows.DELETE)
	if err != nil || h == nil {
		return ErrConflict
	}
	defer h.Close()
	s, _, err := r.snapshot(h)
	if err != nil || r.intent.Phase != "removing" || s.config.StartType != mgr.StartDisabled || s.status.State != svc.Stopped {
		return ErrConflict
	}
	if err := unregisterSource(r.intent.ID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return h.Delete()
}
