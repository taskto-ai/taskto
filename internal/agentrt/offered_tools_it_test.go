package agentrt

import (
	"strings"
	"testing"
)

func TestTheSidecarTakesAListOfItsToolsAndRefusesOthers(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{nil, {}, {"ask_question"}} {
		sub, err := s.client.Submit(ctx, conv, Input{Content: "hello", OfferedTools: names})
		if err != nil {
			t.Fatalf("offered %v: %v", names, err)
		}
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("offered %v: wait = %+v, %v", names, settled, err)
		}
	}
	for name, bad := range map[string]Input{
		"an unknown tool":     {OfferedTools: []string{"no_such_tool"}},
		"a repeated tool":     {OfferedTools: []string{"ask_question", "ask_question"}},
		"with denied classes": {OfferedTools: []string{"ask_question"}, DeniedClasses: []string{}},
	} {
		bad.Content = "hello"
		if _, err := s.client.Submit(ctx, conv, bad); err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
