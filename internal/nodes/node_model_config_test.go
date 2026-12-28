package nodes

import (
	"encoding/json"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodemodels"
)

const testModelKey = "the-key-of-the-test-0001"

func testModel(t *testing.T) nodemodels.Declared {
	t.Helper()
	key, err := nodemodels.ParseKey(testModelKey)
	if err != nil {
		t.Fatal(err)
	}
	return nodemodels.Declared{Program: nodemodels.LMStudio, Address: nodemodels.LMStudio.DefaultAddress(), Key: key}
}

func TestTheModelSectionIsStrictAndOffUnlessSet(t *testing.T) {
	if settings, err := parseNodeConfig([]byte(`{}`)); err != nil || settings.Model.set() {
		t.Fatalf("%+v %v", settings, err)
	}
	for _, text := range []string{`{"model":{"program":"ollama","address":"127.0.0.1:11434"}}`, `{"model":{"program":"lmstudio","address":"[::1]:1234"}}`} {
		settings, err := parseNodeConfig([]byte(text))
		if err != nil || !settings.Model.set() {
			t.Fatalf("%s: %+v %v", text, settings, err)
		}
		if again, err := json.Marshal(settings.document()); err != nil || !strings.Contains(string(again), settings.Model.Address.String()) {
			t.Errorf("%s is written as %s %v", text, again, err)
		}
	}
	for _, section := range []string{
		`null`, `true`, `{}`, `"127.0.0.1:11434"`, `{"program":"ollama"}`, `{"address":"127.0.0.1:11434"}`, `{"program":"other","address":"127.0.0.1:11434"}`, `{"program":"","address":"127.0.0.1:11434"}`,
		`{"program":"ollama","address":"localhost:11434"}`, `{"program":"ollama","address":"192.0.2.1:11434"}`, `{"program":"ollama","address":"0.0.0.0:11434"}`, `{"program":"ollama","address":"127.0.0.1"}`,
		`{"program":"ollama","address":"http://127.0.0.1:11434"}`, `{"program":"ollama","address":null}`, `{"program":"ollama","address":"127.0.0.1:11434","key":"k"}`,
		`{"program":"ollama","address":"127.0.0.1:11434","path":"/api"}`, `{"program":"ollama","address":"127.0.0.1:1","address":"127.0.0.1:2"}`, `{"Program":"ollama","address":"127.0.0.1:1"}`,
	} {
		if settings, err := parseNodeConfig([]byte(`{"model":` + section + `}`)); err == nil {
			t.Errorf("%s is accepted: %+v", section, settings.Model)
		}
	}
}
