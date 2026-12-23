package auth

import (
	"reflect"
	"strings"
	"testing"
)

func TestAnAssistantGrantEncodesANewSwitchOnlyWhenItIsOn(t *testing.T) {
	const before = `{"host":"client.example","open":"ask","change":true,"files":false,"routines":true,"shared":false}`
	var g AssistantGrant
	if err := g.Scan(before); err != nil {
		t.Fatal(err)
	}
	if got, err := g.Value(); err != nil || got != before {
		t.Fatalf("a stored grant is encoded again as %v (%v), want %s", got, err, before)
	}
}

func TestEverySwitchOfAnAssistantGrantIsAudited(t *testing.T) {
	auditedAs := map[string]string{"cli_accounts": "propose_accounts"}
	kind := reflect.TypeFor[AssistantGrant]()
	for i := range kind.NumField() {
		field := kind.Field(i)
		if field.Type.Kind() != reflect.Bool {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if other, ok := auditedAs[name]; ok {
			name = other
		}
		g := &AssistantGrant{Open: "blocked"}
		if off, ok := g.details(false)[name]; !ok || off != false {
			t.Errorf("%s off is audited as %v", name, off)
		}
		reflect.ValueOf(g).Elem().Field(i).SetBool(true)
		if on := g.details(false)[name]; on != true {
			t.Errorf("%s on is audited as %v", name, on)
		}
	}
}

func TestTheCodingCLISwitchOfAnAssistantGrantIsAudited(t *testing.T) {
	for cli, want := range map[string]string{"": "off", "ask": "ask", "unknown": "off"} {
		g := &AssistantGrant{Open: "ask", CLI: cli}
		if got := g.details(false)["cli"]; got != want {
			t.Errorf("cli %q is audited as %v, want %s", cli, got, want)
		}
	}
	var none *AssistantGrant
	if none.AsksForCLI() {
		t.Error("a token with no grant asks for a coding CLI")
	}
}
