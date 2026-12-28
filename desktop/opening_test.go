package main

import (
	"errors"
	"io"
	"os"
	"slices"
	"testing"
)

func TestTheAppStartsWithTasktoAndKeepsThisComputerHidden(t *testing.T) {
	const server = "https://a.example"
	updated := func(window bool) *trial { return &trial{journal: journal{Window: window}} }
	atAStart := &trial{journal: journal{Quit: true, ClientRan: true, Hidden: true, Window: true}.forAStart()}
	for name, c := range map[string]struct {
		hidden bool
		after  *trial
		asked  bool
		server string
		link   bool
		want   opening
	}{
		"a saved server":                             {server: server, want: opening{taskto: true}},
		"no server yet":                              {want: opening{panel: true}},
		"a pairing link":                             {server: server, link: true, want: opening{panel: true}},
		"a pairing link and no server":               {link: true, want: opening{panel: true}},
		"a hidden start":                             {hidden: true, server: server, want: opening{}},
		"a hidden start that asks for taskto":        {hidden: true, asked: true, server: server, want: opening{taskto: true}},
		"after an update, all closed":                {hidden: true, after: updated(false), server: server, want: opening{}},
		"after an update, taskto was open":           {hidden: true, after: updated(true), server: server, want: opening{taskto: true}},
		"after an update, This computer was open":    {after: updated(false), server: server, want: opening{panel: true}},
		"after an update, both were open":            {after: updated(true), server: server, want: opening{panel: true, taskto: true}},
		"after an update on quit or at a start":      {after: atAStart, server: server, want: opening{taskto: true}},
		"after such an update, with no server":       {after: atAStart, want: opening{panel: true}},
		"after such an update, by a pairing link":    {after: atAStart, server: server, link: true, want: opening{panel: true}},
		"after an update, with no server, was shown": {after: updated(false), want: opening{panel: true}},
	} {
		if got := atStart(c.hidden, c.after, c.asked, c.server, c.link); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestOnlyAPairingLinkIsALink(t *testing.T) {
	good := "taskto://pair?server=https%3A%2F%2Fa.example&code=" + testCode
	if link := linkIn([]string{"-open", good}); link == nil || link.Server != "https://a.example" {
		t.Errorf("%+v", link)
	}
	if link := linkIn([]string{"-open", "taskto://pair", "https://a.example"}); link != nil {
		t.Errorf("%+v", link)
	}
}

func TestTheFirstAddressIsSavedThenOpenedAndThePageGoes(t *testing.T) {
	var did []string
	var fails error
	panel := testPanel(t, newLocalClient("none", func() {}))
	panel.openTaskto = func(server string) error { did = append(did, "open "+server); return fails }
	panel.hide = func() { did = append(did, "hide") }
	if err := panel.OpenServer("http://a.example"); !errors.Is(err, errServer) || len(did) != 0 {
		t.Fatalf("%v %q", err, did)
	}
	fails = errUpdating
	if err := panel.OpenServer("https://a.example"); !errors.Is(err, errWindow) {
		t.Fatal(err)
	}
	fails = nil
	if err := panel.OpenServer("https://b.example/"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"open https://a.example", "open https://b.example", "hide"}; !slices.Equal(did, want) {
		t.Errorf("%q", did)
	}
	if saved := panel.settings.load().Server; saved != "https://b.example" {
		t.Errorf("saved %q", saved)
	}
}

func TestARefusedLaunchStaysBehindTaskto(t *testing.T) {
	for open, want := range map[bool]int{true: 0, false: 1} {
		panel, _ := servicePanel(t, "client", userService)
		markPaired(t, panel)
		shown := 0
		orShow(panel.begin, func() { unless(func() bool { return open }, func() { shown++ }) })
		if shown != want {
			t.Errorf("taskto open %v: This computer was shown %d times", open, shown)
		}
	}
}

func TestWithNoTrayOneWindowIsAlwaysInReach(t *testing.T) {
	t.Setenv(fakeMode, "window")
	d := &desktop{taskto: &tasktoWindow{program: os.Args[0], output: io.Discard}}
	t.Cleanup(d.taskto.close)
	if d.withoutPanel(false) || !d.withoutPanel(true) {
		t.Error("with taskto closed, only a tray leads to the app")
	}
	if err := d.taskto.open("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if !d.withoutPanel(false) {
		t.Error("the open taskto window doesn't count, and its frame leads to This computer")
	}
	d.taskto.close()
	if d.withoutPanel(false) {
		t.Error("a closed taskto window still counts")
	}
}
