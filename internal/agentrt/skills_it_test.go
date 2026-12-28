package agentrt

import (
	"strings"
	"testing"
)

func TestSkillsSection(t *testing.T) {
	s := startSidecar(t, "TASKTO_AGENT_SCRIPT_TOKENS_PER_SECOND=0")
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	system := func(in Input) string {
		t.Helper()
		in.Content = "system"
		sub, err := s.client.Submit(ctx, conv, in)
		if err != nil {
			t.Fatal(err)
		}
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("wait = %+v, %v", settled, err)
		}
		return lastAssistant(t, s.client, conv)
	}
	index := "- quote (yours): Quote. When asked for a quote.\n"

	if got := system(Input{}); strings.Contains(got, "read_skill") {
		t.Fatalf("without skills: %q", got)
	}
	got := system(Input{Skills: index})
	if !strings.Contains(got, "read it with read_skill before you act") || !strings.Contains(got, "- quote (yours): Quote. When asked for a quote.") {
		t.Fatalf("with a skill: %q", got)
	}
	s.kill()
	s.start()
	if got := system(Input{Skills: index}); !strings.Contains(got, "- quote (yours)") {
		t.Fatalf("after a restart: %q", got)
	}
	if got := system(Input{Skills: ""}); strings.Contains(got, "quote (yours)") || strings.Contains(got, "read_skill") {
		t.Fatalf("cleared: %q", got)
	}

	for name, bad := range map[string]string{
		"too long":          strings.Repeat("a", 8193),
		"a control byte":    "a\x00b",
		"an escape":         "a\x1bb",
		"a carriage return": "a\rb",
	} {
		if _, err := s.client.Submit(ctx, conv, Input{Content: "x", Skills: bad}); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
