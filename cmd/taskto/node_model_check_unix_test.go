//go:build linux || darwin

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
)

func TestTheModelCheckOnlyReadsTheAddressThatIsSet(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	refuses := false
	program := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if refuses {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"type":"llm","key":"a"},{"type":"llm","key":"b"},{"type":"embedding","key":"c"}]}`))
	}))
	defer program.Close()
	calls := func() string {
		mu.Lock()
		defer mu.Unlock()
		said := strings.Join(asked, "\n")
		asked = nil
		return said
	}
	m := modelRun{open: openTempState(t), in: modelTestKey + "\n"}
	check := func(want nodereport.ModelCheck, says string) {
		t.Helper()
		text, err := m.run("check")
		if err != nil || !strings.Contains(text, says) || strings.Contains(text, modelTestKey) {
			t.Errorf("it says %q %v", text, err)
		}
		out, err := m.run("check", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := nodereport.Read[nodereport.ModelCheck](out); err != nil || got != want {
			t.Errorf("%q %v, want %+v", out, err, want)
		}
	}
	set := func(address string) {
		t.Helper()
		if _, err := m.run("set", "lmstudio", "--address", address, "--key-stdin"); err != nil {
			t.Fatal(err)
		}
	}

	check(nodereport.ModelCheck{State: nodereport.ModelOff}, "off")
	set(program.Listener.Addr().String())
	if said := calls(); said != "" {
		t.Fatalf("setting the address asked %q", said)
	}
	check(nodereport.ModelCheck{State: nodereport.ModelAnswers, Models: 2}, "models taskto can use: 2")
	read := "GET /api/v1/models Bearer " + modelTestKey
	if said := calls(); said != read+"\n"+read {
		t.Errorf("the check asked %q", said)
	}
	mu.Lock()
	refuses = true
	mu.Unlock()
	check(nodereport.ModelCheck{State: nodereport.ModelKey}, "key")
	program.Close()
	check(nodereport.ModelCheck{State: nodereport.ModelSilent}, "nothing answers")
	if _, err := m.run("check", "127.0.0.1:1"); err == nil {
		t.Error("the check takes an address")
	}
}
