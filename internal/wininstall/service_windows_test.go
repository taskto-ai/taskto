package wininstall

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestServiceACL(t *testing.T) {
	for _, owner := range []string{"SY", "BA"} {
		sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;0xf01ff;;;SY)(A;;0xf01ff;;;BA)")
		must(t, err)
		if !serviceAccess(sd) {
			t.Fatal("refused trusted service")
		}
	}
	for _, spec := range []string{
		"O:WD" + serviceDACL,
		"O:SY" + serviceDACL + "(A;;WP;;;AU)",
		"O:BA" + serviceDACL + "(A;;WD;;;WD)",
		"O:SYD:P(A;;0xf01ff;;;BA)",
		"O:SYD:(A;;0xf01ff;;;SY)(A;;0xf01ff;;;BA)",
		"O:BA",
	} {
		sd, err := windows.SecurityDescriptorFromString(spec)
		must(t, err)
		if serviceAccess(sd) {
			t.Fatal("accepted changed service list or owner", spec)
		}
	}
	if serviceAccess(nil) {
		t.Fatal("accepted absent descriptor")
	}
}

func TestServiceConfiguration(t *testing.T) {
	const path = "C:\\Program Files\\taskto\\node\\taskto.exe"
	good := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		ServiceStartName: "LocalSystem",
		BinaryPathName:   "\"" + path + "\" node supervise",
	}
	if !serviceConfig(good, path) {
		t.Fatal("rejected the installed service")
	}
	for _, change := range []func(*mgr.Config){
		func(c *mgr.Config) { c.ServiceStartName = "LocalService" },
		func(c *mgr.Config) { c.ServiceType |= windows.SERVICE_INTERACTIVE_PROCESS },
		func(c *mgr.Config) { c.StartType = mgr.StartManual },
		func(c *mgr.Config) { c.ErrorControl = mgr.ErrorIgnore },
		func(c *mgr.Config) { c.DelayedAutoStart = true },
		func(c *mgr.Config) { c.Dependencies = []string{"extra"} },
		func(c *mgr.Config) { c.LoadOrderGroup = "group" },
		func(c *mgr.Config) { c.SidType = windows.SERVICE_SID_TYPE_UNRESTRICTED },
		func(c *mgr.Config) { c.BinaryPathName += " --extra" },
		func(c *mgr.Config) { c.BinaryPathName = path + " node supervise" },
	} {
		c := good
		change(&c)
		if serviceConfig(c, path) {
			t.Fatal("accepted changed service", c)
		}
	}
	actions := restartActions()
	if len(actions) != 3 {
		t.Fatal(actions)
	}
	for i, delay := range []time.Duration{time.Second, 5 * time.Second, 30 * time.Second} {
		if actions[i].Type != mgr.ServiceRestart || actions[i].Delay != delay {
			t.Fatal(actions)
		}
	}
}
