package nodes

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/apierr"
)

var statusNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func statusOwner() supervisorMetadata {
	var own unix.Stat_t
	dir, err := os.MkdirTemp("", "owner")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.Remove(dir) }()
	if err := unix.Stat(dir, &own); err != nil {
		panic(err)
	}
	return supervisorMetadata{GateUID: own.Uid, GateGID: own.Gid}
}

func noAncestors(string) error { return nil }

func statusDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func putStatus(t *testing.T, dir string, status GateStatus) {
	t.Helper()
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	if err := writeGateStatus(state, status); err != nil {
		t.Fatal(err)
	}
}

func putStatusText(t *testing.T, dir, text string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, gateStatusName)
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readGateStatusNow(dir string, now time.Time) (GateStatus, StatusState) {
	return readGateStatusAt(dir, statusOwner(), noAncestors, now)
}

func validStatus(at time.Time) GateStatus {
	return GateStatus{Server: "https://taskto.example", Tunnel: TunnelConnected, Written: at}
}

const validStatusText = `{"server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`

func TestTheStatusFileHoldsTheServerTheTunnelCodeAndTheTimeAndNothingElse(t *testing.T) {
	dir := statusDir(t)
	putStatus(t, dir, validStatus(statusNow))
	data, err := os.ReadFile(filepath.Join(dir, gateStatusName))
	if err != nil || string(data) != validStatusText {
		t.Fatalf("%v %q", err, data)
	}
	info, err := os.Stat(filepath.Join(dir, gateStatusName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("%v %v", err, info)
	}
}

func TestTheStatusFileMayNameTheComputer(t *testing.T) {
	dir := statusDir(t)
	named := validStatus(statusNow)
	named.Node = 12
	putStatus(t, dir, named)
	if status, state := readGateStatusNow(dir, statusNow); state != StatusCurrent || status.Node != 12 {
		t.Fatalf("%+v %v", status, state)
	}
	for _, node := range []string{"0", "-1", "1.5", `"12"`, "null", "[]"} {
		if _, err := parseGateStatus([]byte(strings.TrimSuffix(validStatusText, "}") + `,"node":` + node + "}")); err == nil {
			t.Errorf("a computer of %s was taken", node)
		}
	}
}

func TestTheStatusFileIsWrittenThroughANewFileThatIsSyncedAndReplacesTheOldOne(t *testing.T) {
	dir := statusDir(t)
	var files, dirs int
	defer func(f func(*os.File) error, d func(int) error) { syncFile, syncDirectory = f, d }(syncFile, syncDirectory)
	syncFile = func(f *os.File) error { files++; return f.Sync() }
	syncDirectory = func(fd int) error { dirs++; return unix.Fsync(fd) }
	putStatus(t, dir, GateStatus{Tunnel: TunnelUnpaired, Written: statusNow})
	putStatus(t, dir, validStatus(statusNow))
	if files != 2 || dirs != 2 {
		t.Fatalf("file syncs %d, directory syncs %d", files, dirs)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != gateStatusName {
		t.Fatalf("%v %v", err, entries)
	}
	if status, state := readGateStatusNow(dir, statusNow); state != StatusCurrent || status.Tunnel != TunnelConnected {
		t.Fatalf("%v %v", status, state)
	}
}

func TestAFailedStatusWriteLeavesTheOldFileAndNoTemporaryFile(t *testing.T) {
	dir := statusDir(t)
	putStatus(t, dir, validStatus(statusNow))
	defer func(f func(*os.File) error) { syncFile = f }(syncFile)
	syncFile = func(*os.File) error { return errors.New("no space") }
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	if err := writeGateStatus(state, GateStatus{Tunnel: TunnelRetrying, Written: statusNow}); err == nil {
		t.Fatal("a failed sync was hidden")
	}
	entries, _ := os.ReadDir(dir)
	data, _ := os.ReadFile(filepath.Join(dir, gateStatusName))
	if len(entries) != 1 || string(data) != validStatusText {
		t.Fatalf("%v %q", entries, data)
	}
}

func TestTheStatusReaderSeparatesCurrentStaleMissingAndInvalid(t *testing.T) {
	dir := statusDir(t)
	if _, state := readGateStatusNow(dir, statusNow); state != StatusMissing {
		t.Fatalf("missing: %v", state)
	}
	putStatus(t, dir, validStatus(statusNow))
	if status, state := readGateStatusNow(dir, statusNow.Add(gateStatusStale)); state != StatusCurrent || status != validStatus(statusNow) {
		t.Fatalf("current: %v %v", status, state)
	}
	if status, state := readGateStatusNow(dir, statusNow.Add(gateStatusStale+time.Second)); state != StatusStale || status.Tunnel != TunnelConnected {
		t.Fatalf("stale: %v %v", status, state)
	}
	putStatusText(t, dir, "not json", 0600)
	if _, state := readGateStatusNow(dir, statusNow); state != StatusInvalid {
		t.Fatalf("invalid: %v", state)
	}
	if _, state := readGateStatusNow(filepath.Join(dir, "absent"), statusNow); state != StatusInvalid {
		t.Fatalf("a missing directory: %v", state)
	}
}

func TestTheStatusReaderRefusesAnythingButOneObjectOfItsThreeKeys(t *testing.T) {
	for name, text := range map[string]string{
		"empty":            "",
		"an array":         `[]`,
		"an extra key":     `{"server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z","credential":"x"}`,
		"a missing key":    `{"server":"https://taskto.example","tunnel":"connected"}`,
		"a repeated key":   `{"server":"https://taskto.example","server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`,
		"a number":         `{"server":"https://taskto.example","tunnel":"connected","written":5}`,
		"an unknown code":  `{"server":"https://taskto.example","tunnel":"flying","written":"2026-01-02T03:04:05Z"}`,
		"a local time":     `{"server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05+02:00"}`,
		"a loose time":     `{"server":"https://taskto.example","tunnel":"connected","written":"2026-01-02t03:04:05z"}`,
		"a future time":    `{"server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T04:04:05Z"}`,
		"a path":           `{"server":"/etc/shadow","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`,
		"a server query":   `{"server":"https://taskto.example/?token=x","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`,
		"a second object":  validStatusText + validStatusText,
		"text after":       validStatusText + " x",
		"bytes over limit": `{"server":"` + strings.Repeat("a", gateStatusLimit) + `","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`,
	} {
		dir := statusDir(t)
		putStatusText(t, dir, text, 0600)
		if _, state := readGateStatusNow(dir, statusNow); state != StatusInvalid {
			t.Errorf("%s: %v", name, state)
		}
	}
	dir := statusDir(t)
	putStatusText(t, dir, `{"server":"","tunnel":"unpaired","written":"2026-01-02T03:04:05Z"}`, 0600)
	if status, state := readGateStatusNow(dir, statusNow); state != StatusCurrent || status.Server != "" || status.Tunnel != TunnelUnpaired {
		t.Fatalf("an unpaired gate: %v %v", status, state)
	}
}

func TestTheStatusReaderChecksTheFilesOwnerModeAndLinks(t *testing.T) {
	dir := statusDir(t)
	putStatusText(t, dir, validStatusText, 0644)
	if _, state := readGateStatusNow(dir, statusNow); state != StatusInvalid {
		t.Errorf("a readable file: %v", state)
	}
	putStatusText(t, dir, validStatusText, 0600)
	if _, state := readGateStatusAt(dir, supervisorMetadata{GateUID: statusOwner().GateUID + 1, GateGID: statusOwner().GateGID}, noAncestors, statusNow); state != StatusInvalid {
		t.Errorf("another owner: %v", state)
	}
	if err := os.Link(filepath.Join(dir, gateStatusName), filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	if _, state := readGateStatusNow(dir, statusNow); state != StatusInvalid {
		t.Errorf("a second link: %v", state)
	}
	_ = os.Remove(filepath.Join(dir, "second"))
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(other, []byte(validStatusText), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, gateStatusName))
	if err := os.Symlink(other, filepath.Join(dir, gateStatusName)); err != nil {
		t.Fatal(err)
	}
	if _, state := readGateStatusNow(dir, statusNow); state != StatusInvalid {
		t.Errorf("a link: %v", state)
	}
	loose := statusDir(t)
	putStatusText(t, loose, validStatusText, 0600)
	if err := os.Chmod(loose, 0755); err != nil {
		t.Fatal(err)
	}
	if _, state := readGateStatusNow(loose, statusNow); state != StatusInvalid {
		t.Errorf("an open directory: %v", state)
	}
	refused := func(string) error { return errors.New("not root's") }
	good := statusDir(t)
	putStatusText(t, good, validStatusText, 0600)
	if _, state := readGateStatusAt(good, statusOwner(), refused, statusNow); state != StatusInvalid {
		t.Errorf("an ancestor that is not root's: %v", state)
	}
}

type statusLog struct {
	mu   sync.Mutex
	list []GateStatus
}

func (l *statusLog) write(s GateStatus) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, s)
	return nil
}

func (l *statusLog) codes() []TunnelCode {
	l.mu.Lock()
	defer l.mu.Unlock()
	codes := make([]TunnelCode, len(l.list))
	for i, s := range l.list {
		codes[i] = s.Tunnel
	}
	return codes
}

func (l *statusLog) waitFor(t *testing.T, code TunnelCode) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(l.codes(), code) {
		if time.Now().After(deadline) {
			t.Fatalf("%q was never published: %v", code, l.codes())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (r *gateRun) keepStatus(log *statusLog) {
	r.tunnel.status = newGateStatusKeeper(log.write, r.report.add, func() time.Time { return statusNow })
}

func TestThePublishedStateFollowsEveryChangeOfTheTunnelAndRepeatsNothing(t *testing.T) {
	f := newFakeServer(t, false)
	refuse := func(err error) func(context.Context, gateRecord) (net.Conn, error) {
		return func(context.Context, gateRecord) (net.Conn, error) { return nil, err }
	}
	for name, row := range map[string]struct {
		load func() (gateRecord, recordState)
		dial func(context.Context, gateRecord) (net.Conn, error)
		want []TunnelCode
	}{
		"not paired":        {load: func() (gateRecord, recordState) { return gateRecord{}, recordUnpaired }, want: []TunnelCode{TunnelUnpaired}},
		"account disabled":  {load: always(f.record0()), dial: refuse(errTunnelAccountOff), want: []TunnelCode{TunnelConnecting, TunnelAccountOff}},
		"no workspaces":     {load: always(f.record0()), dial: refuse(errTunnelNoWorkspaces), want: []TunnelCode{TunnelConnecting, TunnelNoWorkspaces}},
		"any other refusal": {load: always(f.record0()), dial: refuse(errTunnelRefused), want: []TunnelCode{TunnelConnecting, TunnelRetrying}},
	} {
		log := &statusLog{}
		g := startGate(t, row.load, tunnelIdleLimit, productionTunnelEndpoint())
		g.keepStatus(log)
		if row.dial != nil {
			g.tunnel.dial = row.dial
		}
		g.sleeps.after = 3
		g.start()
		_ = g.waitEnd(t)
		got := log.codes()
		if len(got) > len(row.want) {
			got = got[:len(row.want)]
		}
		if !slices.Equal(got, row.want) {
			t.Errorf("%s: %v, want %v", name, log.codes(), row.want)
		}
		for i := 1; i < len(log.codes()); i++ {
			if log.codes()[i] == log.codes()[i-1] {
				t.Errorf("%s: a state was written twice in a row: %v", name, log.codes())
			}
		}
	}
}

func TestAComputerThatWaitsToBeAcceptedNeverReadsAsOffline(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(attempt int) (int, string) {
		switch attempt {
		case 1, 2:
			return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces)
		case 3:
			return http.StatusNotFound, ""
		case 4:
			return http.StatusBadGateway, ""
		}
		return http.StatusCreated, ""
	}
	log := &statusLog{}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.keepStatus(log)
	g.serveNode()
	g.start()
	log.waitFor(t, TunnelConnected)
	want := []TunnelCode{TunnelConnecting, TunnelNoWorkspaces, TunnelRetrying, TunnelConnected}
	if got := log.codes(); !slices.Equal(got[:min(len(got), len(want))], want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestAnUnusableRecordARevokedComputerAndAProtocolRefusalArePublishedAndHeld(t *testing.T) {
	f := newFakeServer(t, false)
	for name, row := range map[string]struct {
		load func() (gateRecord, recordState)
		dial error
		want TunnelCode
	}{
		"unusable record": {load: func() (gateRecord, recordState) { return gateRecord{}, recordUnknown }, want: TunnelRecordUnusable},
		"revoked":         {load: always(f.record0()), dial: errTunnelRevoked, want: TunnelRevoked},
		"protocol":        {load: always(f.record0()), dial: errTunnelProtocol, want: TunnelProtocol},
	} {
		log := &statusLog{}
		g := startGate(t, row.load, tunnelIdleLimit, productionTunnelEndpoint())
		g.keepStatus(log)
		if row.dial != nil {
			dial := row.dial
			g.tunnel.dial = func(context.Context, gateRecord) (net.Conn, error) { return nil, dial }
		}
		g.serveNode()
		g.start()
		log.waitFor(t, row.want)
		g.cancel()
		_ = g.waitEnd(t)
		if got := log.codes(); got[len(got)-1] != row.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestAConnectedGatePublishesTheServerAndTheStatusFileNeverHoldsTheCredential(t *testing.T) {
	f := newFakeServer(t, false)
	dir := statusDir(t)
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.tunnel.status = newGateStatusKeeper(func(s GateStatus) error { return writeGateStatus(state, s) }, g.report.add, time.Now)
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("%+v", result)
	}
	status, current := readGateStatusNow(dir, time.Now())
	if current != StatusCurrent || status.Tunnel != TunnelConnected || status.Server != f.server.URL {
		t.Fatalf("%v %v", status, current)
	}
	g.cancel()
	_ = g.waitEnd(t)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", err, entries)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{f.credential, testAccount.Identity, "Bearer"} {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s holds %q", entry.Name(), secret)
			}
		}
	}
}

func TestTheStatusIsWrittenAgainOnATimerSoALiveGateIsNeverStale(t *testing.T) {
	log := &statusLog{}
	keeper := newGateStatusKeeper(log.write, func(string) {}, func() time.Time { return statusNow })
	keeper.every = 5 * time.Millisecond
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { keeper.keep(stop); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if len(log.codes()) != 0 {
		t.Fatalf("a state nobody reported was written: %v", log.codes())
	}
	keeper.note("https://taskto.example", TunnelConnected)
	deadline := time.Now().Add(5 * time.Second)
	for len(log.codes()) < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(stop)
	<-done
	if got := log.codes(); len(got) < 3 {
		t.Fatalf("%v", got)
	}
}

func TestAFailedStatusWriteIsReportedWithoutAPathOrAnError(t *testing.T) {
	var reports []string
	keeper := newGateStatusKeeper(func(GateStatus) error { return errors.New("open /var/lib/taskto/node-gate: denied") }, func(m string) { reports = append(reports, m) }, time.Now)
	keeper.note("https://taskto.example", TunnelConnected)
	if len(reports) != 1 || strings.Contains(reports[0], "/var") || strings.Contains(reports[0], "denied") {
		t.Fatalf("%q", reports)
	}
}

func TestEveryTunnelCodeIsInTheClosedListAndOnlyThere(t *testing.T) {
	want := []TunnelCode{"unpaired", "record_unusable", "connecting", "connected", "retrying", "revoked", "account_disabled", "no_workspaces", "protocol"}
	if !slices.Equal(tunnelCodes, want) {
		t.Fatalf("%v", tunnelCodes)
	}
}
