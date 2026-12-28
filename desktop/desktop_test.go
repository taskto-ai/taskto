package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	fakeMode  = "TASKTO_DESKTOP_FAKE"
	fakeSeen  = "TASKTO_DESKTOP_SEEN"
	fakeSays  = "TASKTO_DESKTOP_SAYS"
	fakeFail  = "TASKTO_DESKTOP_FAIL"
	fakeCode  = "TASKTO_DESKTOP_CODE"
	fakeRules = "TASKTO_DESKTOP_RULES"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeMode); mode != "" {
		os.Exit(fake(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fake(mode string, args []string) int {
	note := func(text string) {
		file, err := os.OpenFile(os.Getenv(fakeSeen), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer file.Close()
		fmt.Fprintln(file, text)
	}
	if mode == "speaks" {
		return fakeSpeaker(args)
	}
	if mode == fakeAgents {
		return fakeAgentCommand(filepath.Base(os.Args[0]), args, note)
	}
	if len(args) > 2 && args[1] == "service" {
		return fakeServiceCommand(args[2], note)
	}
	if len(args) > 1 && args[1] == "sudo-rules" {
		return fakeSudoRules(args[2:], note)
	}
	if mode == "client" && args[1] != "serve" {
		note(strings.Join(args, " "))
		if args[1] == "pair" || args[1] == "pair-account" || slices.Contains(args, "--key-stdin") {
			code, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			note(strings.TrimSpace(code))
		}
		if answer, known := os.LookupEnv(fakeCode); known && args[1] == "pair-account" {
			fmt.Print(answer)
			return 0
		}
		fmt.Print(os.Getenv(fakeSays))
		if why, fails := os.LookupEnv(fakeFail); fails {
			fmt.Fprint(os.Stderr, why)
			return 1
		}
		return 0
	}
	fmt.Println(strings.Join(args, " "))
	switch mode {
	case "working":
		line, _ := nodeactivity.New(true, []nodeactivity.Item{nodeactivity.At(nodeactivity.Turn, "claude", time.Now())}).Line()
		_, _ = os.Stdout.Write(line)
		_, _ = os.Stdout.Write(nodeactivity.RefusesPasswordless.Line())
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "orders":
		line, _ := nodeactivity.New(false, []nodeactivity.Item{nodeactivity.At(nodeactivity.Turn, "claude", time.Now())}).Line()
		_, _ = os.Stdout.Write(line)
		orders := bufio.NewScanner(os.Stdin)
		for orders.Scan() {
			fmt.Println(orders.Text())
		}
		fmt.Println("closed")
	case "client":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println("bye")
	case "holds":
		orders := bufio.NewScanner(os.Stdin)
		for orders.Scan() {
			note(orders.Text())
			if strings.HasPrefix(orders.Text(), "hold ") {
				fmt.Print(os.Getenv(fakeSays))
			}
		}
	case "refuses":
		fmt.Fprintln(os.Stderr, "it must not be able to act as root")
		return 1
	case "stuck":
		time.Sleep(time.Minute)
	case "window":
		note(strings.Join(args, " "))
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			note(lines.Text())
		}
		note("end")
	}
	return 0
}

const testCode = "ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23-4567"

func TestOnlyThePanelReachesTheApp(t *testing.T) {
	gate := &panelGate{}
	reached := 0
	handler := gate.middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached++ }))
	try := func(ids ...string) int {
		r := httptest.NewRequest(http.MethodPost, "/wails/runtime", nil)
		for _, id := range ids {
			r.Header.Add(windowIDHeader, id)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if try("0") != http.StatusForbidden || try() != http.StatusForbidden {
		t.Fatal("a request passed before the panel was named")
	}
	gate.allow(1)
	for _, ids := range [][]string{{}, {"2"}, {"01"}, {"1", "2"}, {"2", "1"}, {""}} {
		if try(ids...) != http.StatusForbidden {
			t.Fatalf("%q passed", ids)
		}
	}
	if try("1") != http.StatusOK || reached != 1 {
		t.Fatalf("the panel was refused, or another passed: %d", reached)
	}
}

func TestPairLinks(t *testing.T) {
	link, err := parsePairLink("taskto://pair?server=https%3A%2F%2FTaskto.example.com%3A443&code=" + testCode)
	if err != nil || link.Server != "https://taskto.example.com" || link.Code != testCode {
		t.Fatalf("%+v %v", link, err)
	}
	link, err = parsePairLink("taskto://pair?server=http%3A%2F%2Flocalhost%3A3000&code=" + testCode)
	if err != nil || link.Server != "http://localhost:3000" || link.Code != testCode {
		t.Fatalf("the link Settings makes: %+v %v", link, err)
	}
	for _, bad := range []string{
		"", "https://pair?server=https://a.example&code=" + testCode,
		"taskto://other?server=https://a.example&code=" + testCode,
		"taskto://pair?server=http://a.example&code=" + testCode,
		"taskto://pair?server=https://u:p@a.example&code=" + testCode,
		"taskto://pair?server=https://a.example/x&code=" + testCode,
		"taskto://pair?server=https://a.example&code=--help",
		"taskto://pair?server=https://a.example&server=https://b.example&code=" + testCode,
		"taskto://pair?server=https://a.example&extra=1&code=" + testCode,
	} {
		if _, err := parsePairLink(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestAServerWithAnInternationalNameIsTheOneTheWebviewReports(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Bücher.example":           "https://xn--bcher-kva.example",
		"https://b%C3%BCcher.example":      "https://xn--bcher-kva.example",
		"https://bücher.example:443/":      "https://xn--bcher-kva.example",
		"https://bücher.example:8443":      "https://xn--bcher-kva.example:8443",
		"https://my_server.example":        "https://my_server.example",
		"https://bücher.my_server.example": "https://xn--bcher-kva.my_server.example",
	} {
		server, err := serverOrigin(raw)
		if err != nil || server != want {
			t.Errorf("%s: %q %v", raw, server, err)
		}
		if !(windowPolicy{server}).stays(want + "/spaces/1") {
			t.Errorf("%s: its own page was refused", raw)
		}
	}
	for _, raw := range []string{"https://bü\u2028cher.example", "https://bücher.example\uff0fevil.example", "https://bücher\uff20evil.example", "https://bücher.example\uff1a8443", "https://bücher\uff05.example"} {
		if server, err := serverOrigin(raw); err == nil {
			t.Errorf("the impossible name %q became %q", raw, server)
		}
	}
	if sameOrigin("https://xn--bcher-kva.example", "https://bucher.example/") {
		t.Error("another name was taken for the server")
	}
}

func TestTheWindowStaysOnItsServer(t *testing.T) {
	server := "https://taskto.example.com"
	for address, want := range map[string]bool{
		server: true, server + "/api/x?y": true, "https://TASKTO.example.com:443/": true,
		"http://taskto.example.com/": false, "https://taskto.example.com.evil.example/": false,
		"https://taskto.example.com@evil.example/": false, "https://taskto.example.com:8443/": false,
		"wails://localhost/": false, "file:///etc/passwd": false, "javascript:1": false,
	} {
		if sameOrigin(server, address) != want {
			t.Errorf("%s: want %v", address, want)
		}
	}
	page := windowPolicy{server}
	for address, want := range map[string]bool{
		"about:blank": true, "about:srcdoc": true, "blob:" + server + "/1-2": true, server + "/spaces/1": true,
		"blob:https://evil.example/1": false, "blob:null/1": false, "about:config": false, "data:text/html,x": false, "taskto://pair": false, "": false,
	} {
		if page.stays(address) != want {
			t.Errorf("%s: want %v", address, want)
		}
	}
	for address, want := range map[string]bool{server + "/w/1": true, "blob:" + server + "/1": true, "about:blank": false, "about:srcdoc": false, "": false, "https://evil.example/": false} {
		if page.replacesPage(address) != want {
			t.Errorf("a new window for %q: want %v", address, want)
		}
	}
	if sameOrigin("", "about:blank") || opensOutside("file:///etc/passwd") || opensOutside("taskto://pair") {
		t.Error("an address with no server or another scheme was accepted")
	}
}

func fakeClient(t *testing.T, mode string) *localClient {
	t.Helper()
	t.Setenv(fakeMode, mode)
	client := newLocalClient(os.Args[0], func() {})
	t.Cleanup(client.stop)
	return client
}

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if holds() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func logged(client *localClient) string {
	_, log := client.snapshot()
	return strings.Join(log, "|")
}

func inState(client *localClient, want clientState) func() bool {
	return func() bool { state, _ := client.snapshot(); return state == want }
}

func TestTheClientStartsOnceAndEndsWhenItsPipeCloses(t *testing.T) {
	client := fakeClient(t, "client")
	for range 3 {
		if err := client.start(); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the client started", func() bool { return logged(client) != "" })
	client.stop()
	if state, _ := client.snapshot(); state != clientStopped || logged(client) != "node serve --with-app|bye" {
		t.Fatalf("%s %q", state, logged(client))
	}
}

func TestStartingWhileStoppingStartsAgain(t *testing.T) {
	client := fakeClient(t, "stuck")
	client.stopWait = 500 * time.Millisecond
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client started", func() bool { return logged(client) != "" })
	stopped := make(chan struct{})
	go func() { defer close(stopped); client.stop() }()
	eventually(t, "the stop began", func() bool { state, _ := client.snapshot(); return state == clientStopping })
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if state, _ := client.snapshot(); state != clientRunning {
		t.Fatalf("the second start was lost: %s", state)
	}
}

func TestAClientThatIgnoresTheStopIsEnded(t *testing.T) {
	client := fakeClient(t, "stuck")
	client.stopWait = 50 * time.Millisecond
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	stuck := client.child
	client.stop()
	if state, _ := client.snapshot(); state != clientStopped || !stuck.ended() {
		t.Fatalf("%s, its process ended: %v", state, stuck.ended())
	}
}

func TestAStopNeverWaitsForTheOneItTells(t *testing.T) {
	client := fakeClient(t, "client")
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	stopping := client.child
	release := make(chan struct{})
	defer close(release)
	client.changed = func() { <-release }
	go client.stop()
	eventually(t, "the client ended", stopping.ended)
}

func TestARefusalIsShown(t *testing.T) {
	client := fakeClient(t, "refuses")
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client failed", inState(client, clientFailed))
	view := testPanel(t, client).Overview()
	if view.Client != clientFailed || view.Problem != "it must not be able to act as root" {
		t.Fatalf("%+v", view)
	}
}

func TestWhatTheClientRunsIsShownWhileItRuns(t *testing.T) {
	client := fakeClient(t, "working")
	panel := testPanel(t, client)
	if panel.Overview().Activity != nil {
		t.Fatal("a stopped client is shown at work")
	}
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client told what it runs", func() bool { return client.doing() != nil })
	doing := panel.Overview().Activity
	if !doing.Paused || len(doing.Running) != 1 || doing.Running[0].Name != "claude" || strings.Contains(logged(client), "taskto-activity") {
		t.Fatalf("%+v %q", doing, logged(client))
	}
	client.stop()
	if panel.Overview().Activity != nil {
		t.Fatal("a stopped client still shows work")
	}
}

func TestTheOverviewSaysWhyNewWorkIsRefusedWhileTheClientRuns(t *testing.T) {
	client := fakeClient(t, "working")
	panel := testPanel(t, client)
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client told that it refuses work", func() bool { return panel.Overview().Refuses == nodeactivity.RefusesPasswordless })
	if strings.Contains(logged(client), "taskto-refuses-work") {
		t.Errorf("%q", logged(client))
	}
	client.hear(strings.TrimSpace(string(nodeactivity.RefusesNothing.Line())))
	if got := panel.Overview().Refuses; got != nodeactivity.RefusesNothing {
		t.Errorf("after the check passed: %q", got)
	}
	client.hear(strings.TrimSpace(string(nodeactivity.RefusesUAC.Line())))
	client.stop()
	if got := panel.Overview().Refuses; got != nodeactivity.RefusesNothing {
		t.Errorf("a stopped client refuses work: %q", got)
	}
}

func TestPausingIsACommandOfTheClient(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeSeen, seen)
	panel := testPanel(t, fakeClient(t, "client"))
	for _, paused := range []bool{true, false} {
		if err := panel.SetPaused(paused); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(seen)
	if string(data) != "node pause\nnode resume\n" {
		t.Fatalf("%q", data)
	}
}

func TestAMissingProgramIsAnError(t *testing.T) {
	client := newLocalClient(filepath.Join(t.TempDir(), "none"), func() {})
	if client.start() == nil || !inState(client, clientFailed)() {
		t.Fatal("no error")
	}
	client.stop()
}

func testPanel(t *testing.T, client *localClient) *Panel {
	t.Helper()
	return &Panel{client: client, stateDir: t.TempDir(), settings: settingsFile{filepath.Join(t.TempDir(), "s", "settings.json")}, pairingOff: func(string) bool { return false }}
}

func TestPairingTakesTheOfferShownOnceAndGivesTheCodeOnStdin(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeSeen, seen)
	t.Setenv(fakeSays, `{"phrase":"one two three"}`+"\n")
	panel := testPanel(t, fakeClient(t, "client"))
	panel.offer(pairLink{Server: "https://first.example", Code: testCode})
	shown := panel.Overview().Offer
	panel.offer(pairLink{Server: "https://a.example", Code: testCode})
	if _, err := panel.AcceptPairing(shown); !errors.Is(err, errOffer) {
		t.Fatalf("an offer that replaced the one shown was accepted: %v", err)
	}
	if _, err := os.Stat(seen); err == nil {
		t.Fatal("a link alone ran the client")
	}
	view := whoseIs(t, panel, `{"state":"valid","account":"ana@a.example"}`)
	if view.Pending != "https://a.example" {
		t.Fatalf("%+v", view)
	}
	pairing, err := panel.AcceptPairing(view.Offer)
	if err != nil || pairing != (Pairing{Phrase: "one two three"}) {
		t.Fatalf("%+v %v", pairing, err)
	}
	data, _ := os.ReadFile(seen)
	if string(data) != "node pair-account --server https://a.example --json\n"+testCode+"\nnode pair --server https://a.example --json\n"+testCode+"\n" {
		t.Fatalf("%q", data)
	}
	if _, err := panel.AcceptPairing(view.Offer); err == nil {
		t.Fatal("a link was used twice")
	}
}

func TestAPairedComputerKeepsItsServer(t *testing.T) {
	panel := testPanel(t, newLocalClient("none", func() {}))
	if err := panel.SetServer("https://before.example"); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]any{"credential": "x", "status.json": tunnelStatus{Server: "https://paired.example", Tunnel: "connected", Written: time.Now()}} {
		data, _ := json.Marshal(content)
		if err := os.WriteFile(filepath.Join(panel.stateDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := panel.SetServer("https://other.example"); !errors.Is(err, errPaired) {
		t.Fatalf("the server of a paired computer was changed: %v", err)
	}
	if view := panel.Overview(); view.Server != "https://paired.example" {
		t.Fatalf("%+v", view)
	}
}

func TestAnOldTunnelStateIsNotShown(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	for age, want := range map[time.Duration]string{0: "connected", 14 * time.Minute: "connected", 16 * time.Minute: "", -6 * time.Minute: ""} {
		data, _ := json.Marshal(tunnelStatus{Server: "https://a.example", Tunnel: "connected", Written: now.Add(-age)})
		if err := os.WriteFile(filepath.Join(dir, "status.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readTunnel(dir, now).Tunnel; got != want {
			t.Errorf("%s old: %q, want %q", age, got, want)
		}
	}
}

func TestTheTasktoWindowIsAProcessOfItsOwn(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeMode, "window")
	t.Setenv(fakeSeen, seen)
	window := &tasktoWindow{program: os.Args[0], output: io.Discard}
	t.Cleanup(window.close)
	lines := func() []string { data, _ := os.ReadFile(seen); return strings.Fields(string(data)) }
	for _, server := range []string{"https://a.example", "https://a.example", "https://b.example"} {
		if err := window.open(server); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the second server's window started", func() bool { return slices.Contains(lines(), "https://b.example") })
	window.close()
	want := []string{"-window", "https://a.example", "show", "end", "-window", "https://b.example", "end"}
	if got := lines(); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestAWindowEndsWithTheApp(t *testing.T) {
	shows, ends := 0, 0
	followOrders(strings.NewReader("show\nhttps://evil.example\nshow\n"), func() { shows++ }, func(path string) { t.Errorf("opened %q", path) }, func(value string) { t.Errorf("computer %q", value) }, func() { ends++ })
	if shows != 2 || ends != 1 {
		t.Fatalf("%d %d", shows, ends)
	}
}

func TestAnElevatedStartIsRefusedAndExplained(t *testing.T) {
	var told []string
	tell := func(text string) { told = append(told, text) }
	if refuseElevated(false, tell) || len(told) != 0 {
		t.Fatal("an ordinary start was refused")
	}
	if !refuseElevated(true, tell) || len(told) != 1 || !slices.Contains([]string{wordsIn(english)["elevated"], wordsIn(portuguese)["elevated"]}, told[0]) {
		t.Fatalf("%q", told)
	}
}
