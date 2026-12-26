package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTheTrayTellsTheTruthBesideAService(t *testing.T) {
	const stopped, failed = clientStopped, clientFailed
	paired := trayFacts{paired: true, client: stopped}
	runs, idle, protected := Service{serviceUser, true}, Service{serviceUser, false}, Service{serviceProtected, false}
	for name, c := range map[string]struct {
		facts  trayFacts
		beside serviceFacts
		state  trayState
		line   string
	}{
		"connected":           {paired, serviceFacts{runs, "connected", true}, trayConnected, "Connected: through the installed service"},
		"after a failure":     {trayFacts{paired: true, client: failed}, serviceFacts{runs, "connected", true}, trayConnected, "Connected: through the installed service"},
		"no link":             {paired, serviceFacts{runs, "retrying", true}, trayOffline, "Offline: the installed service is not connected"},
		"revoked":             {paired, serviceFacts{runs, "revoked", true}, trayAttention, "Needs attention: this computer was removed on the server"},
		"stopped":             {paired, serviceFacts{idle, "connected", true}, trayAttention, "Needs attention: the installed service does not seem to run, open This computer"},
		"protected":           {paired, serviceFacts{protected, "", true}, trayOffline, "This computer has the protected install, so the app runs nothing"},
		"protected, unpaired": {trayFacts{client: stopped}, serviceFacts{protected, "", false}, trayOffline, "This computer has the protected install, so the app runs nothing"},
		"not paired":          {trayFacts{client: stopped}, serviceFacts{runs, "", false}, trayAttention, "Needs attention: this computer is not paired"},
		"a link waits":        {trayFacts{offered: true, client: stopped}, serviceFacts{protected, "", false}, trayAttention, "Needs attention: answer the pairing request in This computer"},
		"the app's own runs":  {trayFacts{paired: true, client: clientRunning, tunnel: "connected"}, serviceFacts{runs, "connected", true}, trayConnected, "Connected"},
		"not known":           {paired, serviceFacts{Service{}, "", true}, trayAttention, "Needs attention: the client did not start, open This computer"},
		"no service":          {paired, serviceFacts{Service{serviceNone, false}, "connected", false}, trayOffline, "Offline"},
	} {
		look := wordsIn(english).lookBeside(c.facts, c.beside, true)
		if look.state != c.state || look.line != c.line || look.tooltip != "taskto · "+c.line {
			t.Errorf("%s: %+v", name, look)
		}
	}
	if look := wordsIn(portuguese).lookBeside(paired, serviceFacts{runs, "connected", true}, true); look.line != "Conectado: pelo serviço instalado" || !look.canStart || look.canStop {
		t.Errorf("%+v", look)
	}
}

func markConnected(t *testing.T, panel *Panel) {
	t.Helper()
	status := fmt.Sprintf(`{"tunnel":"connected","written":%q}`, time.Now().UTC().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(panel.stateDir, "status.json"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTheTrayReadsTheServicesOwnLink(t *testing.T) {
	panel, _ := servicePanel(t, "client", userService)
	markPaired(t, panel)
	markConnected(t, panel)
	if panel.begin() == nil {
		t.Fatal("a client was started beside the service")
	}
	if found := panel.beside(); found != (serviceFacts{Service{serviceUser, true}, "connected", true}) {
		t.Fatalf("%+v", found)
	}
	if err := panel.MoveFromService(); err != nil {
		t.Fatal(err)
	}
	if found := panel.beside(); found.service.State != serviceNone || found.unstarted {
		t.Fatalf("after the move: %+v", found)
	}
}
