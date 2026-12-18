package wintest

import (
	"crypto/rand"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var systemLog = flag.String("system-log", "", "file the test binary writes its output to when it runs as a service")

type holder struct{ done <-chan struct{} }

func (h holder) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case <-h.done:
			status <- svc.Status{State: svc.StopPending}
			return false, 0
		case req := <-requests:
			if req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				status <- svc.Status{State: svc.StopPending}
				return false, 0
			}
			if req.Cmd == svc.Interrogate {
				status <- req.CurrentStatus
			}
		}
	}
}

func Main(m *testing.M) int {
	if !slices.ContainsFunc(os.Args[1:], func(a string) bool { return strings.HasPrefix(a, "-system-log=") }) {
		return m.Run()
	}
	flag.Parse()
	out, err := os.Create(*systemLog)
	if err != nil {
		return 3
	}
	os.Stdout, os.Stderr = out, out
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = svc.Run("taskto-test", holder{done})
	}()
	code := m.Run()
	fmt.Fprintf(out, "EXIT %d\n", code)
	_ = out.Sync()
	close(done)
	<-ended
	return code
}

func RunAsSystem(t *testing.T) bool {
	t.Helper()
	if *systemLog != "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "system.log")
	name := "taskto-test-" + strings.ToLower(rand.Text()[:12])
	manager, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Disconnect() }()
	service, err := manager.CreateService(name, exe, mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartManual, ErrorControl: mgr.ErrorIgnore},
		"-test.run=^"+t.Name()+"$", "-test.v", "-test.count=1", "-test.timeout=8m", "-system-log="+log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = service.Control(svc.Stop)
		_ = service.Delete()
		_ = service.Close()
	})
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(9 * time.Minute)
	for {
		status, err := service.Query()
		if err != nil {
			t.Fatal(err)
		}
		if status.State == svc.Stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the test did not finish as the local system")
		}
		time.Sleep(500 * time.Millisecond)
	}
	text, _ := os.ReadFile(log)
	if !strings.Contains(string(text), "EXIT 0") || strings.Contains(string(text), "--- FAIL") {
		t.Fatalf("as the local system:\n%s", text)
	}
	t.Logf("as the local system:\n%s", text)
	return true
}

type Account struct {
	Name, Password string
	SID            *windows.SID
}

func NewAccount(t *testing.T, prefix string) Account {
	t.Helper()
	name := prefix + strings.ToLower(rand.Text()[:8])
	password := "Aa1!" + rand.Text()[:10]
	if out, err := execNet("user", name, password, "/add"); err != nil {
		t.Fatalf("making a test account: %v %s", err, out)
	}
	sid, _, _, err := windows.LookupSID("", name)
	if err != nil {
		_, _ = execNet("user", name, "/delete")
		t.Fatal(err)
	}
	made := sid.String()
	t.Cleanup(func() {
		if now, _, _, err := windows.LookupSID("", name); err == nil && now.String() == made {
			_, _ = execNet("user", name, "/delete")
		}
	})
	return Account{name, password, sid}
}

func (a Account) Logon(t *testing.T) windows.Token {
	t.Helper()
	host, err := windows.ComputerName()
	if err != nil {
		t.Fatal(err)
	}
	var token windows.Token
	const interactive, defaultProvider = 2, 0
	ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW").Call(
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(a.Name))), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(host))),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(a.Password))), interactive, defaultProvider, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = token.Close() })
	return token
}
