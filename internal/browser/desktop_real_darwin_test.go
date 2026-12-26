package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func realMacChrome(t *testing.T) string {
	t.Helper()
	if os.Getenv("TASKTO_MACOS_BROWSER_IT") != "1" {
		t.Skip("a real Chrome test: set TASKTO_MACOS_BROWSER_IT=1 to run it")
	}
	withSignatureCheck(t)
	bin, err := FindChrome("", "/usr/bin:/bin")
	if err != nil {
		t.Fatalf("TASKTO_MACOS_BROWSER_IT=1 but no signed Google Chrome was found: %v", err)
	}
	return bin
}

func TestRealChromeStartsFromItsSignedApplicationAndEndsWithItsPipe(t *testing.T) {
	bin := realMacChrome(t)
	h := &DesktopHost{State: shortState(t), Chrome: bin}
	cmdR, cmdW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := h.Start(acct(1), ProcSpec{Program: Chromium, Kind: Testing}, []*os.File{cmdR, outW})
	if err != nil {
		t.Fatal(err)
	}
	cmdR.Close()
	outW.Close()
	t.Cleanup(func() { outR.Close(); _ = signalGroup(cmd.Process.Pid, sigKill); _ = cmd.Wait() })
	if !strings.HasSuffix(cmd.Args[len(cmd.Args)-1], "about:blank") || !strings.Contains(strings.Join(cmd.Args, " "), "--remote-debugging-pipe") {
		t.Errorf("the command: %v", cmd.Args)
	}
	time.Sleep(3 * time.Second)
	cmdW.Close()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Chrome kept running after its DevTools pipe closed")
	}
	h.LeaderGone(Testing, cmd.Process.Pid)
	if !waitGroupEnded(cmd.Process.Pid, 10*time.Second) {
		t.Error("a process of Chrome's group is left")
	}
}

func TestRealChromeBehindTheFilterNeverReachesAPrivateAddress(t *testing.T) {
	bin := realMacChrome(t)
	var hits atomic.Int64
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("<!doctype html><title>private</title>"))
	}))
	t.Cleanup(site.Close)
	h := &DesktopHost{State: shortState(t), Chrome: bin, Filtered: true}
	sitePort := site.Listener.Addr().(*net.TCPAddr).Port
	var seen refusals
	m := NewManager(Config{Host: h, Filter: &FilterConfig{ports: []int{80, sitePort}, refused: seen.add}, StartTimeout: 90 * time.Second, StopGrace: 2 * time.Second})
	t.Cleanup(m.Close)
	started, cancelStart := context.WithTimeout(context.Background(), m.startBudget()+10*time.Second)
	defer cancelStart()
	if err := m.Start(started, acct(1), Testing); err != nil {
		t.Fatalf("Chrome did not start, so nothing was shown about the filter: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	port := strconv.Itoa(sitePort)
	for _, target := range []string{"127.0.0.1:" + port, "localhost:" + port, "169.254.169.254", "[::1]:" + port} {
		res, err := m.Do(ctx, acct(1), Action{Op: OpOpen, Browser: Testing, URL: "http://" + target + "/"})
		if problem := notRefusedByTheFilter(res.Tab, err, seen.of(target)); problem != "" {
			t.Errorf("%s was not refused by the filter: %s", target, problem)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("the private site was asked %d times", hits.Load())
	}
	rec, found, err := readRecordOf(h, Testing)
	if err != nil || !found {
		t.Fatalf("no record of the browser: %v", err)
	}
	if err := m.Stop(ctx, acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	if !waitGroupEnded(rec.PGID, 10*time.Second) {
		t.Error("Chrome's group outlived its stop")
	}
}

func readRecordOf(h *DesktopHost, kind Kind) (procRecord, bool, error) {
	root, err := os.OpenRoot(DesktopPaths(h.State).Root)
	if err != nil {
		return procRecord{}, false, err
	}
	defer root.Close()
	return readRecord(root, kind)
}
