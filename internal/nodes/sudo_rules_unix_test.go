//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/privcheck"
)

func rulesOf(commands ...string) privcheck.Inspection {
	listing := privcheck.SudoListing{Program: "/usr/bin/sudo", Defaults: []string{"secure_path=/usr/bin"}, Rules: []privcheck.SudoRule{{RunAs: "(ALL)", Tags: []string{}, Command: "ALL"}}}
	for _, command := range commands {
		listing.Rules = append(listing.Rules, privcheck.SudoRule{RunAs: "(root)", Tags: []string{}, Command: command, Passwordless: true})
	}
	return privcheck.Inspection{Rules: privcheck.SudoRules{Listings: []privcheck.SudoListing{listing}}}
}

type fakeAccount struct {
	mu     sync.Mutex
	seen   privcheck.Inspection
	stamp  string
	probes int
	probe  func() privcheck.Inspection
}

func (a *fakeAccount) set(seen privcheck.Inspection, stamp string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen, a.stamp = seen, stamp
}

func (a *fakeAccount) inspect() (privcheck.Inspection, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.probes++
	if a.probe != nil {
		return a.probe(), nil
	}
	return a.seen, nil
}

func (a *fakeAccount) stamps() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stamp
}

func (a *fakeAccount) rules(state *NodeState) *accountRules {
	return &accountRules{inspect: a.inspect, accepted: readSudoAcceptanceAt(state.Path), stamps: a.stamps, seen: a.stamps()}
}

func (a *fakeAccount) accept(state *NodeState, list string) error {
	return acceptSudoRules(state, list, sudoAcceptHost{rules: a.rules(state), byAgent: func() bool { return false }, lock: LockNodeState, now: time.Now})
}

func accountWith(seen privcheck.Inspection) *fakeAccount { return &fakeAccount{seen: seen} }

func TestAnAcceptedListIsAskedAgainWhenItChangesInAnyWay(t *testing.T) {
	state, _ := newUserHome(t)
	first := rulesOf("/usr/bin/set-dns Google")
	account := accountWith(first)
	if err := account.rules(state).check(); !errors.Is(err, errSudoRulesNew) || whyRefused(err) != nodeactivity.RefusesRules {
		t.Fatalf("a list nobody accepted: %v", err)
	}
	if err := account.accept(state, first.Rules.Mark()); err != nil {
		t.Fatal(err)
	}
	accepted := account.rules(state)
	if err := accepted.check(); err != nil || !accepted.restricted() {
		t.Fatalf("the accepted list: %v, restricted %v", err, accepted.restricted())
	}
	docker := rulesOf("/usr/bin/set-dns Google")
	docker.Rules.Docker = true
	for name, now := range map[string]privcheck.Inspection{
		"one more":         rulesOf("/usr/bin/set-dns Google", "/usr/bin/set-theme"),
		"another":          rulesOf("/usr/bin/set-dns *"),
		"docker's group":   docker,
		"none any more":    rulesOf(),
		"no sudo at all":   {},
		"in another order": rulesOf("/usr/bin/set-theme", "/usr/bin/set-dns Google"),
	} {
		account.set(now, "")
		rules := account.rules(state)
		if err := rules.check(); !errors.Is(err, errSudoRulesChanged) || !rules.restricted() || whyRefused(err) != nodeactivity.RefusesRules {
			t.Errorf("%s: %v, restricted %v", name, err, rules.restricted())
		}
		if err := account.accept(state, first.Rules.Mark()); !errors.Is(err, errSudoRulesMoved) {
			t.Errorf("%s: the old list was accepted again: %v", name, err)
		}
	}
}

func TestTheDockerGroupAloneIsAcceptedBeforeAnythingRuns(t *testing.T) {
	state, _ := newUserHome(t)
	inGroup := privcheck.Inspection{Rules: privcheck.SudoRules{Docker: true}}
	account := accountWith(inGroup)
	if err := account.rules(state).check(); !errors.Is(err, errSudoRulesNew) || whyRefused(err) != nodeactivity.RefusesRules {
		t.Fatalf("a group nobody accepted: %v", err)
	}
	report, err := sudoRulesReport(account.rules(state))
	if err != nil || report.State != nodereport.SudoNew || !report.Docker || len(report.Rules) != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	if err := nodereport.Write(io.Discard, report); err != nil {
		t.Fatalf("the report can't be told: %v", err)
	}
	if err := account.accept(state, report.List); err != nil {
		t.Fatal(err)
	}
	accepted := account.rules(state)
	if err := accepted.check(); err != nil || !accepted.restricted() {
		t.Fatalf("the accepted group: %v, restricted %v", err, accepted.restricted())
	}
	if report, err := sudoRulesReport(account.rules(state)); err != nil || report.State != nodereport.SudoAccepted {
		t.Fatalf("%+v %v", report, err)
	}
	account.set(privcheck.Inspection{Problems: []string{"sudo -k"}, BehindCache: &inGroup.Rules}, "")
	if err := account.rules(state).check(); err == nil || listChanged(err) {
		t.Fatalf("a cached password beside the accepted group: %v", err)
	}
	account.set(privcheck.Inspection{}, "")
	if err := account.rules(state).check(); !errors.Is(err, errSudoRulesChanged) {
		t.Fatalf("out of the group: %v", err)
	}
}

func TestAcceptingThatTheRulesAreGoneLeavesTheRestrictedMode(t *testing.T) {
	state, _ := newUserHome(t)
	account := accountWith(rulesOf("/usr/bin/set-theme"))
	if err := account.accept(state, account.seen.Rules.Mark()); err != nil {
		t.Fatal(err)
	}
	account.set(privcheck.Inspection{}, "")
	report, err := sudoRulesReport(account.rules(state))
	if err != nil || report.State != nodereport.SudoChanged || len(report.Rules) != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	if err := account.accept(state, report.List); err != nil {
		t.Fatal(err)
	}
	rules := account.rules(state)
	if err := rules.check(); err != nil || rules.restricted() {
		t.Fatalf("%v, restricted %v", err, rules.restricted())
	}
	if err := account.accept(state, report.List); !errors.Is(err, errNoSudoRules) {
		t.Fatalf("an ordinary account: %v", err)
	}
}

func TestWhatIsAsGoodAsRootIsNeverAcceptedNorRun(t *testing.T) {
	state, _ := newUserHome(t)
	narrow := rulesOf("/usr/bin/set-theme")
	account := accountWith(narrow)
	if err := account.accept(state, narrow.Rules.Mark()); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		seen  privcheck.Inspection
		want  nodeactivity.Refusal
		state string
		ends  bool
	}{
		"a wide rule":         {privcheck.Inspection{Problems: []string{"NOPASSWD: ALL"}, Wide: true}, nodeactivity.RefusesPasswordless, nodereport.SudoRefused, true},
		"a cached password":   {privcheck.Inspection{Problems: []string{"sudo -k"}}, nodeactivity.RefusesPasswordless, nodereport.SudoRefused, false},
		"an unfinished check": {privcheck.Inspection{Unfinished: errors.New("too slow")}, nodeactivity.RefusesUnchecked, nodereport.SudoUnchecked, false},
	} {
		t.Run(name, func(t *testing.T) {
			account.set(tc.seen, "")
			err := account.rules(state).check()
			if whyRefused(err) != tc.want || err == nil || listChanged(err) != tc.ends {
				t.Fatalf("%v is %q, ends work %v", err, whyRefused(err), listChanged(err))
			}
			for _, list := range []string{narrow.Rules.Mark(), tc.seen.Rules.Mark()} {
				if err := account.accept(state, list); !errors.Is(err, errNodeActsAsRoot) {
					t.Fatalf("it was accepted: %v", err)
				}
			}
			if report, err := sudoRulesReport(account.rules(state)); err != nil || report.State != tc.state || report.List != "" || len(report.Reasons) != 1 {
				t.Fatalf("%+v %v", report, err)
			}
		})
	}
	root := &accountRules{inspect: func() (privcheck.Inspection, error) { return privcheck.Inspection{}, errNodeRoot }, accepted: readSudoAcceptanceAt(state.Path)}
	if err := root.check(); !errors.Is(err, errNodeRoot) {
		t.Fatalf("root: %v", err)
	}
}

func TestNothingAnAgentStartedAcceptsTheList(t *testing.T) {
	state, _ := newUserHome(t)
	account := accountWith(rulesOf("/usr/bin/set-theme"))
	mark := account.seen.Rules.Mark()
	byAgent := sudoAcceptHost{rules: account.rules(state), byAgent: func() bool { return true }, lock: LockNodeState, now: time.Now}
	if err := acceptSudoRules(state, mark, byAgent); !errors.Is(err, errSudoRulesByAgent) {
		t.Fatalf("a program without new privileges: %v", err)
	}
	release, err := LockNodeState(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := account.accept(state, mark); !errors.Is(err, errSudoRulesRunning) {
		t.Fatalf("while the node runs: %v", err)
	}
	release()
	if _, found, _ := readSudoAcceptance(state.Root); found {
		t.Fatal("an acceptance was kept")
	}
}

func TestADamagedAcceptanceIsNone(t *testing.T) {
	state, _ := newUserHome(t)
	account := accountWith(rulesOf("/usr/bin/set-theme"))
	mark := account.seen.Rules.Mark()
	good := `{"version":1,"list":"` + mark + `","accepted":"2026-01-02T03:04:05Z"}`
	for name, tc := range map[string]struct {
		text string
		mode os.FileMode
		ok   bool
	}{
		"as written":         {good + "\n", 0o600, true},
		"another version":    {strings.Replace(good, `:1,`, `:2,`, 1), 0o600, false},
		"another field":      {strings.Replace(good, `}`, `,"any":true}`, 1), 0o600, false},
		"no time":            {strings.Replace(good, `2026-01-02T03:04:05Z`, ``, 1), 0o600, false},
		"another list":       {strings.Replace(good, mark, strings.Repeat("0", 64), 1), 0o600, false},
		"no list":            {strings.Replace(good, mark, "*", 1), 0o600, false},
		"writable by others": {good, 0o622, false},
		"empty":              {"", 0o600, false},
	} {
		if err := os.WriteFile(filepath.Join(state.Path, sudoRulesFile), []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(state.Path, sudoRulesFile), tc.mode); err != nil {
			t.Fatal(err)
		}
		rules := account.rules(state)
		if err := rules.check(); (err == nil) != tc.ok || !rules.restricted() || err != nil && !errors.Is(err, errRulesUnaccepted) {
			t.Errorf("%s: %v, restricted %v", name, err, rules.restricted())
		}
	}
}

type servedAccount struct {
	account *fakeAccount
	state   *NodeState
	hold    nodeactivity.Holding
	halts   atomic.Int32
}

func serveAccount(t *testing.T, account *fakeAccount) *servedAccount {
	t.Helper()
	state, home := newUserHome(t)
	if err := account.accept(state, account.seen.Rules.Mark()); err != nil {
		t.Fatal(err)
	}
	host, _ := testUserHost(t, state, home)
	host.rules = account.rules(state)
	host.privileges = host.rules.check
	served := &servedAccount{account: account, state: state, hold: WorkSwitch(state)}
	halt := &workHalt{}
	halt.set(func() { served.halts.Add(1) })
	ctx, cancel := context.WithCancel(t.Context())
	swept, ended := make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- serveUserMode(ctx, NodeOptions{halt: halt, Sweep: func() error { close(swept); return nil }}, host)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	select {
	case <-swept:
	case err := <-ended:
		ended <- err
		t.Fatal(err)
	}
	return served
}

func TestWhatRunsIsEndedAndNothingStartsWhenTheListChanges(t *testing.T) {
	first := rulesOf("/usr/bin/set-theme")
	served := serveAccount(t, accountWith(first))
	if served.hold.Now() != nodeactivity.Free || !served.hold.Restricted() {
		t.Fatalf("an accepted list: %q, restricted %v", served.hold.Now(), served.hold.Restricted())
	}
	served.account.set(rulesOf("/usr/bin/set-theme", "/usr/bin/set-dns"), "written")
	if served.hold.Now() != nodeactivity.UnsafeAccount || served.hold.Refusal() != nodeactivity.RefusesRules || !served.hold.Restricted() {
		t.Fatalf("a changed list: %q, %q", served.hold.Now(), served.hold.Refusal())
	}
	eventually(t, "what runs to be ended", func() bool { return served.halts.Load() > 0 })
	served.account.set(first, "written back")
	if served.hold.Now() != nodeactivity.Free {
		t.Fatalf("the accepted list is back: %q", served.hold.Refusal())
	}
	served.account.set(privcheck.Inspection{Problems: []string{"sudo -k"}}, "touched")
	halted := served.halts.Load()
	if served.hold.Now() != nodeactivity.UnsafeAccount {
		t.Fatal("a cached password lets work start")
	}
	time.Sleep(50 * time.Millisecond)
	if served.halts.Load() != halted {
		t.Fatal("a cached password ended what runs")
	}
}

func accountOfSudo(t *testing.T) (account *fakeAccount, answer func(stamp, now, withoutCache, rules string)) {
	t.Helper()
	dir := t.TempDir()
	write := func(now, withoutCache, rules string) {
		listing := "Matching Defaults entries for me on host:\n    secure_path=/usr/bin\n\nUser me may run the following commands on host:\n    (ALL) ALL\n" + rules
		script := "#!/bin/sh\ncase \"$*\" in\n'-n true') exit " + now + ";;\n'-k -n true') exit " + withoutCache + ";;\n'-n -l') cat <<'END'\n" + listing + "END\nexit 0;;\nesac\nexit 9\n"
		next := filepath.Join(dir, "next")
		if err := os.WriteFile(next, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, filepath.Join(dir, "sudo")); err != nil {
			t.Fatal(err)
		}
	}
	ordinary := func() int { return 1000 }
	account = &fakeAccount{probe: func() privcheck.Inspection {
		return privcheck.Process{
			UID: ordinary, EUID: ordinary, Path: dir, Standard: []string{}, Timeout: 20 * time.Second,
			Docker:      func() (bool, error) { return false, nil },
			OwnedByRoot: func(string) error { return nil },
		}.Inspect(context.Background())
	}}
	write("1", "1", narrowSudoRule)
	account.seen = account.probe()
	return account, func(stamp, now, withoutCache, rules string) {
		write(now, withoutCache, rules)
		account.set(privcheck.Inspection{}, stamp)
	}
}

const narrowSudoRule = "    (root) NOPASSWD: /usr/bin/set-theme\n"

func TestWhatSudoAnswersDecidesWhetherRunningWorkEnds(t *testing.T) {
	unlimited := narrowSudoRule + "    (ALL) NOPASSWD: ALL\n"
	for name, tc := range map[string]struct {
		now, withoutCache, rules string
		ends                     bool
	}{
		"unlimited rules":                      {"0", "0", unlimited, true},
		"unlimited rules and a cached one":     {"0", "1", unlimited, true},
		"a cached password":                    {"0", "1", narrowSudoRule, false},
		"a cached password and one more rule":  {"0", "1", narrowSudoRule + "    (root) NOPASSWD: /usr/bin/set-dns\n", true},
		"a cached password and the rules gone": {"0", "1", "", true},
	} {
		t.Run(name, func(t *testing.T) {
			account, answer := accountOfSudo(t)
			served := serveAccount(t, account)
			if served.hold.Now() != nodeactivity.Free {
				t.Fatalf("the accepted list: %q", served.hold.Refusal())
			}
			answer("changed", tc.now, tc.withoutCache, tc.rules)
			if served.hold.Now() != nodeactivity.UnsafeAccount {
				t.Fatal("new work starts")
			}
			if tc.ends {
				eventually(t, "what runs to be ended", func() bool { return served.halts.Load() > 0 })
				return
			}
			time.Sleep(100 * time.Millisecond)
			if served.halts.Load() != 0 {
				t.Fatal("what runs was ended")
			}
			answer("expired", "1", "1", tc.rules)
			if served.hold.Now() != nodeactivity.Free {
				t.Fatalf("the password is forgotten: %q", served.hold.Refusal())
			}
		})
	}
}

func TestARunningNodeDoesNotReadAnAcceptanceWrittenWhileItRuns(t *testing.T) {
	first := rulesOf("/usr/bin/set-theme")
	served := serveAccount(t, accountWith(first))
	wider := rulesOf("/usr/bin/set-theme", "/usr/bin/set-dns")
	forged := `{"version":1,"list":"` + wider.Rules.Mark() + `","accepted":"2026-01-02T03:04:05Z"}`
	if err := os.WriteFile(filepath.Join(served.state.Path, sudoRulesFile), []byte(forged), 0o600); err != nil {
		t.Fatal(err)
	}
	served.account.set(wider, "written")
	if served.hold.Refusal() != nodeactivity.RefusesRules {
		t.Fatalf("a file written while the node runs was read: %q", served.hold.Refusal())
	}
}

func TestTheServerHasNoRouteThatAcceptsTheList(t *testing.T) {
	state, _ := newUserHome(t)
	account := accountWith(rulesOf("/usr/bin/set-theme"))
	mark := account.seen.Rules.Mark()
	hold := nodeactivity.Holding{}.Restricting(func() bool { return true })
	opts := NodeOptions{
		Account: testAccount, pairing: testMark, Hold: hold, halt: &workHalt{}, State: state.Path, StateRoot: state.Root, HomeState: state.Root,
		CLI: NewNodeCLIFactory(NodeCLIConfig{State: state.Path, WorkDir: filepath.Join(state.Path, "work"), Dirs: []string{realTempDir(t)}, Hold: hold}),
	}
	gate, node := tcpPair(t)
	ended := make(chan error, 1)
	go func() { ended <- opts.serve(t.Context(), node) }()
	t.Cleanup(func() {
		_ = gate.Close()
		if err := <-ended; err != nil {
			t.Log(err)
		}
	})
	harness := newGateHarness(t, gate)
	client := h2Client(t, harness.tunnel(1))
	served := framedNode{harness, client, func() {}}
	if traits, err := fetchNodeHealth(t.Context(), asThePairedUser{client}, 5*time.Second); err != nil || !traits.restricted {
		t.Fatalf("a served node does not say that it is restricted: %+v %v", traits, err)
	}
	if opts.halt.halt == nil {
		t.Fatal("a changed list could not end what the node runs")
	}
	body := `{"user":7,"list":"` + mark + `"}`
	for _, path := range []string{"/sudo-rules", "/sudo-rules/accept", "/sudo-rules/users/7", "/health", "/activity/users/7", "/settings", "/account"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
			if status, got := served.do(t, method, path, body); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d %s", method, path, status, got)
			}
		}
	}
	if _, found, _ := readSudoAcceptance(state.Root); found {
		t.Fatal("the server accepted the list")
	}
}

func TestOnlyARestrictedNodeSaysSoToTheServer(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		opts := NodeOptions{Hold: nodeactivity.Holding{}.Restricting(func() bool { return restricted })}
		headers := http.Header{}
		handler := opts.tellRestricted(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { headers = w.Header() }))
		answer := func(path string) http.Header {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			handler.ServeHTTP(&discardResponse{header: http.Header{}}, req)
			return headers
		}
		if got := answer("/health").Get(RestrictedHeader) == "1"; got != restricted {
			t.Errorf("restricted %v: said %v", restricted, got)
		}
		if got := answer("/turns").Get(RestrictedHeader); got != "" {
			t.Errorf("another reply says %q", got)
		}
	}
}

type asThePairedUser struct{ next http.RoundTripper }

func (a asThePairedUser) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set(IdentityHeader, testAccount.Identity)
	return a.next.RoundTrip(r)
}

type discardResponse struct{ header http.Header }

func (d *discardResponse) Header() http.Header       { return d.header }
func (*discardResponse) Write(p []byte) (int, error) { return len(p), nil }
func (*discardResponse) WriteHeader(int)             {}

func TestAPersonCanUnpairWhenTheListChangedAndItsAcceptanceIsForgotten(t *testing.T) {
	state, home := newUserHome(t)
	account := accountWith(rulesOf("/usr/bin/set-theme"))
	if err := account.accept(state, account.seen.Rules.Mark()); err != nil {
		t.Fatal(err)
	}
	account.set(rulesOf("/usr/bin/set-dns"), "")
	host, _ := testUserHost(t, state, home)
	host.rules = account.rules(state)
	host.privileges = host.rules.check
	if _, err := host.admit(); !errors.Is(err, errSudoRulesChanged) {
		t.Fatalf("pairing and serving: %v", err)
	}
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := readSudoAcceptance(state.Root); found || err != nil {
		t.Fatalf("the acceptance outlived the pairing: %v", err)
	}
	account.set(privcheck.Inspection{Problems: []string{"root"}}, "")
	host.rules = account.rules(state)
	host.privileges = host.rules.check
	if err := unpairUserOn(host, func(string) {}); !errors.Is(err, errNodeActsAsRoot) {
		t.Fatalf("an account that can act as root: %v", err)
	}
}

func TestTheServiceOfAPersonChecksTheAcceptedListToo(t *testing.T) {
	host := newProductionUserHost(os.Getuid(), t.TempDir(), nil)
	if reflect.ValueOf(host.privileges).Pointer() != reflect.ValueOf((&accountRules{}).check).Pointer() {
		t.Fatal("the installer and the doctor do not check the accepted list")
	}
}
