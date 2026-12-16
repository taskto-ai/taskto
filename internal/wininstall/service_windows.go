package wininstall

import (
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceDACL = "D:P(A;;0xf01ff;;;SY)(A;;0xf01ff;;;BA)"

func serviceAccess(sd *windows.SECURITY_DESCRIPTOR) bool {
	if sd == nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || !serviceOwner(owner) {
		return false
	}
	want, err := windows.SecurityDescriptorFromString("O:" + owner.String() + serviceDACL)
	return err == nil && want.String() != "" && sd.String() == want.String()
}

func serviceConfig(c mgr.Config, program string) bool {
	return c.ServiceType == windows.SERVICE_WIN32_OWN_PROCESS &&
		c.StartType == mgr.StartAutomatic && !c.DelayedAutoStart && c.ErrorControl == mgr.ErrorNormal &&
		strings.EqualFold(c.ServiceStartName, "LocalSystem") &&
		c.BinaryPathName == windows.ComposeCommandLine([]string{program, "node", "supervise"}) &&
		len(c.Dependencies) == 0 && c.LoadOrderGroup == "" && c.SidType == windows.SERVICE_SID_TYPE_NONE
}

func restartActions() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
}

func checkService(handle *mgr.Service, program string) error {
	r, err := installedRegistration()
	if err != nil || r.program != program {
		return ErrConflict
	}
	_, _, err = r.snapshot(handle)
	return err
}
