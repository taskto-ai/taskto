package main

import (
	"bytes"
	"context"
	"image/png"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

var trayStates = []trayState{trayConnected, trayWorking, trayPaused, trayOffline, trayAttention}

func reportOf(paused bool, running int) *nodeactivity.Report {
	report := nodeactivity.New(paused, slices.Repeat([]nodeactivity.Item{{Kind: nodeactivity.Turn, Name: "claude"}}, running))
	return &report
}

func TestTheTrayShowsOneOfFiveStates(t *testing.T) {
	for name, c := range map[string]struct {
		facts  trayFacts
		want   trayState
		reason string
	}{
		"idle":                       {trayFacts{true, false, clientRunning, "connected", reportOf(false, 0), ""}, trayConnected, ""},
		"no report yet":              {trayFacts{true, false, clientRunning, "connected", nil, ""}, trayConnected, ""},
		"a turn runs":                {trayFacts{true, false, clientRunning, "connected", reportOf(false, 1), ""}, trayWorking, ""},
		"paused":                     {trayFacts{true, false, clientRunning, "connected", reportOf(true, 0), ""}, trayPaused, ""},
		"paused, finishing":          {trayFacts{true, false, clientRunning, "connected", reportOf(true, 1), ""}, trayPaused, ""},
		"starting":                   {trayFacts{true, false, clientRunning, "", nil, ""}, trayOffline, ""},
		"connecting":                 {trayFacts{true, false, clientRunning, "connecting", nil, ""}, trayOffline, ""},
		"link lost during a turn":    {trayFacts{true, false, clientRunning, "retrying", reportOf(false, 1), ""}, trayOffline, ""},
		"link lost while paused":     {trayFacts{true, false, clientRunning, "retrying", reportOf(true, 0), ""}, trayOffline, ""},
		"stopped":                    {trayFacts{true, false, clientStopped, "connected", nil, ""}, trayOffline, ""},
		"stopping":                   {trayFacts{true, false, clientStopping, "connected", reportOf(false, 1), ""}, trayOffline, ""},
		"not paired":                 {trayFacts{false, false, clientStopped, "", nil, ""}, trayAttention, "unpaired"},
		"unpaired while running":     {trayFacts{true, false, clientRunning, "unpaired", nil, ""}, trayAttention, "unpaired"},
		"a link waits for an answer": {trayFacts{false, true, clientStopped, "", nil, ""}, trayAttention, "offered"},
		"waits for confirmation":     {trayFacts{true, false, clientRunning, "no_workspaces", nil, ""}, trayAttention, "no_workspaces"},
		"revoked":                    {trayFacts{true, false, clientRunning, "revoked", nil, ""}, trayAttention, "revoked"},
		"revoked while paused":       {trayFacts{true, false, clientRunning, "revoked", reportOf(true, 0), ""}, trayAttention, "revoked"},
		"account disabled":           {trayFacts{true, false, clientRunning, "account_disabled", nil, ""}, trayAttention, "account_disabled"},
		"pairing damaged":            {trayFacts{true, false, clientRunning, "record_unusable", nil, ""}, trayAttention, "record_unusable"},
		"protocol mismatch":          {trayFacts{true, false, clientRunning, "protocol", nil, ""}, trayAttention, "protocol"},
		"refuses work":               {trayFacts{true, false, clientRunning, "connected", reportOf(false, 1), "passwordless"}, trayAttention, "refuses_passwordless"},
		"rules wait for an answer":   {trayFacts{true, false, clientRunning, "connected", reportOf(false, 0), "rules"}, trayAttention, "refuses_rules"},
		"refuses work, no report":    {trayFacts{true, false, clientRunning, "connected", nil, "uac"}, trayAttention, "refuses_uac"},
		"refuses work and paused":    {trayFacts{true, false, clientRunning, "connected", reportOf(true, 0), "account"}, trayAttention, "refuses_account"},
		"refuses work, link lost":    {trayFacts{true, false, clientRunning, "retrying", nil, "account"}, trayOffline, ""},
		"refused start":              {trayFacts{true, false, clientFailed, "", nil, ""}, trayAttention, "refused"},
	} {
		if state, reason := c.facts.state(); state != c.want || reason != c.reason {
			t.Errorf("%s: %s %q, want %s %q", name, state, reason, c.want, c.reason)
		}
	}
}

func TestTheTrayTextSaysTheStateAndHowMuchRuns(t *testing.T) {
	facts := trayFacts{paired: true, client: clientRunning, tunnel: "connected", doing: reportOf(true, 2)}
	look := wordsIn(english).look(facts, true)
	if look.line != "Paused · 2 running" || look.tooltip != "taskto · Paused · 2 running" || look.pause != "Resume" || !look.canPause || look.canStart || !look.canStop {
		t.Fatalf("%+v", look)
	}
	look = wordsIn(portuguese).look(trayFacts{}, true)
	if look.line != "Precisa de atenção: este computador não está pareado" || look.pause != "Pausar" || look.canPause || look.canStart || look.canStop {
		t.Fatalf("%+v", look)
	}
	facts.doing = reportOf(false, 2*nodeactivity.MaxItems)
	if line := wordsIn(english).look(facts, true).line; line != "Working · 32+ running" {
		t.Fatal(line)
	}
}

func TestTheTrayNeverCallsARefusalAPause(t *testing.T) {
	facts := trayFacts{paired: true, client: clientRunning, tunnel: "connected", doing: reportOf(false, 1), refuses: nodeactivity.RefusesPasswordless}
	for language, want := range map[string][2]string{
		english:    {"Needs attention: new work is refused, sudo or doas works without a password · 1 running", "Pause"},
		portuguese: {"Precisa de atenção: trabalho novo é recusado, o sudo ou o doas funciona sem senha · 1 em execução", "Pausar"},
	} {
		if look := wordsIn(language).look(facts, true); look.line != want[0] || look.tooltip != "taskto · "+want[0] || look.pause != want[1] {
			t.Errorf("%+v", look)
		}
	}
}

func TestAClientThatRefusesWorkReachesTheTray(t *testing.T) {
	client := fakeClient(t, "working")
	d := &desktop{client: client, panel: testPanel(t, client)}
	markPaired(t, d.panel)
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	markConnected(t, d.panel)
	eventually(t, "the tray says that new work is refused", func() bool {
		state, reason := d.facts().state()
		return state == trayAttention && reason == "refuses_passwordless"
	})
	client.hear(strings.TrimSpace(string(nodeactivity.RefusesNothing.Line())))
	if state, reason := d.facts().state(); state != trayPaused || reason != "" {
		t.Errorf("after the check passed: %s %q", state, reason)
	}
}

func TestBothLanguagesHaveEveryWord(t *testing.T) {
	table, err := wordTable()
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(table)); !slices.Equal(got, []string{english, portuguese}) {
		t.Fatalf("the languages are %q", got)
	}
	blank := regexp.MustCompile(`\{[a-z]+\}`)
	for key := range table[english] {
		if _, found := table[portuguese][key]; !found {
			t.Errorf("%s is missing in Portuguese", key)
		}
	}
	for key, text := range table[portuguese] {
		other, found := table[english][key]
		if !found || strings.TrimSpace(text) == "" || strings.TrimSpace(other) == "" {
			t.Errorf("%s is missing or empty in a language", key)
		}
		if !slices.Equal(blank.FindAllString(text, -1), blank.FindAllString(other, -1)) {
			t.Errorf("%s has other blanks in Portuguese", key)
		}
	}
	used := append([]string{
		"running", "open_taskto", "this_computer", "start_client", "stop_client", "pause", "resume", "quit", "quit_taskto", "cancel",
		"updates", "update_restart", "update_there", "quit_title", "quit_one", "quit_many", "quit_job", "quit_jobs", "quit_also_job", "quit_also_jobs", "elevated", "window_failure", "window_address", "choose_folder", "sign_in", "sign_in_title", "sign_in_failed", "try_again", reasonRefused, reasonOffered,
		"stop", "stop_title", "stop_one", "stop_many", "stop_job", "stop_jobs", "stop_also_job", "stop_also_jobs",
		reasonService, reasonServiceOffline, reasonServiceStopped, reasonProtected, reasonUnstarted,
	}, tunnelReasons...)
	for _, state := range trayStates {
		used = append(used, string(state))
	}
	for _, refusal := range nodeactivity.Refusals {
		used = append(used, reasonNoWork+string(refusal))
	}
	slices.Sort(used)
	if have := slices.Sorted(maps.Keys(table[english])); !slices.Equal(have, used) {
		t.Errorf("the table has %q, the app uses %q", have, used)
	}
}

func TestTheTrayOffersARestartOnlyForAReadyUpdate(t *testing.T) {
	w := wordsIn(english)
	for state, want := range map[updateState]string{
		updateReady: "Restart to update to v1.1.0", updateWaiting: "Restart to update to v1.1.0",
		updateManual: "Version v1.1.0 is out", updateFailed: "Version v1.1.0 is out", updateDownloading: "Updates", updateCurrent: "Updates",
	} {
		label, ready := w.updateLabel(Update{State: state, Available: "v1.1.0"})
		if label != want || ready != (state == updateReady || state == updateWaiting) {
			t.Errorf("%s: %q %v", state, label, ready)
		}
	}
}

func TestTheSystemsLanguageIsChosen(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, english},
		{map[string]string{"LANG": "pt_BR.UTF-8"}, portuguese},
		{map[string]string{"LANG": "pt_PT.UTF-8"}, portuguese},
		{map[string]string{"LANG": "en_GB.UTF-8"}, english},
		{map[string]string{"LANG": "fr_FR.UTF-8"}, english},
		{map[string]string{"LANG": "pt_BR.UTF-8", "LC_ALL": "C.UTF-8"}, english},
		{map[string]string{"LANG": "pt_BR.UTF-8", "LC_MESSAGES": "en_US.UTF-8"}, english},
		{map[string]string{"LANG": "en_US.UTF-8", "LANGUAGE": "fr:pt_BR:en"}, portuguese},
		{map[string]string{"LANG": "C", "LANGUAGE": "pt_BR"}, english},
	} {
		if got := chooseLanguage(localeLanguages(func(name string) string { return c.env[name] })); got != c.want {
			t.Errorf("%v: %s", c.env, got)
		}
	}
	if chooseLanguage([]string{"de-DE", "pt-BR", "en-US"}) != portuguese || chooseLanguage([]string{"en-BR", "pt-BR"}) != english {
		t.Error("the person's order was not followed")
	}
}

func TestEveryTrayStateHasAShapeOfItsOwn(t *testing.T) {
	for kind, size := range map[string]int{"icon": 64, "template": 44} {
		shapes := map[string]trayState{}
		for _, state := range trayStates {
			picture, err := png.Decode(bytes.NewReader(trayPicture(kind, state)))
			if err != nil {
				t.Fatalf("%s %s: %v", kind, state, err)
			}
			if b := picture.Bounds(); b.Dx() != size || b.Dy() != size {
				t.Errorf("%s %s is %v", kind, state, b)
			}
			var shape strings.Builder
			for y := range size {
				for x := range size {
					r, g, b, a := picture.At(x, y).RGBA()
					if kind == "template" && r+g+b != 0 {
						t.Fatalf("the template %s has a colour", state)
					}
					lit := a > 0x8000
					if kind == "icon" {
						lit = r+g+b < 3*0x3000
					}
					if lit {
						shape.WriteByte('1')
					} else {
						shape.WriteByte('0')
					}
				}
			}
			if same, found := shapes[shape.String()]; found {
				t.Errorf("without colour, %s %s looks like %s", kind, state, same)
			}
			shapes[shape.String()] = state
		}
	}
}

func TestTheTrayIsReadAgainOnAnEventAndByItself(t *testing.T) {
	for name, every := range map[string]time.Duration{"an event": time.Hour, "time": time.Millisecond} {
		ctx, stop := context.WithCancel(t.Context())
		followed, checks, ended := newTray(nil), make(chan struct{}), make(chan struct{})
		go func() {
			defer close(ended)
			followed.follow(ctx, every, func() {
				select {
				case checks <- struct{}{}:
				case <-ctx.Done():
				}
			})
		}()
		<-checks
		if every == time.Hour {
			followed.refresh()
			followed.refresh()
		}
		select {
		case <-checks:
		case <-time.After(10 * time.Second):
			t.Errorf("%s did not read the state again", name)
		}
		stop()
		<-ended
	}
}

func TestAWindowIsShownAgainOnceTheTrayIsGone(t *testing.T) {
	now := time.Now()
	var loss trayLoss
	for i, c := range []struct {
		after time.Duration
		shown bool
		want  bool
	}{
		{0, true, false}, {5, false, false}, {6, false, false}, {10, true, false},
		{15, false, false}, {20, false, true}, {25, false, false}, {30, true, false}, {35, false, false}, {40, false, true},
	} {
		if got := loss.see(c.shown, now.Add(c.after*time.Second)); got != c.want {
			t.Errorf("check %d: %v", i, got)
		}
	}
}

func TestClosingThisComputerNeverLeavesAnAppNobodyCanReach(t *testing.T) {
	for shown, want := range map[bool]string{true: "hide", false: "quit"} {
		did := ""
		closed := &closing{shown: func() bool { return shown }, hide: func() { did += "hide" }, quit: func() { did += "quit" }}
		if closed.request(); did != want {
			t.Errorf("a tray shown %v: %s", shown, did)
		}
	}
}
