package agentrt

import (
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/guidance"
	"taskto.ai/taskto/internal/skills"
)

func TestAgentGuidancePersistsAndClearsWithSkills(t *testing.T) {
	s := startSidecar(t, "TASKTO_AGENT_SCRIPT_TOKENS_PER_SECOND=0")
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	system := func(body any) string {
		t.Helper()
		var sub SubmitResult
		if err := s.client.do(ctx, http.MethodPost, "/conversations/"+itoa(conv)+"/submit", body, &sub); err != nil {
			t.Fatal(err)
		}
		if settled, err := s.client.Wait(ctx, sub.SubmissionID); err != nil || settled.Status != "done" {
			t.Fatalf("wait = %+v, %v", settled, err)
		}
		return lastAssistant(t, s.client, conv)
	}
	standard := system(Input{Content: "system"})
	if strings.Contains(standard, "User guidance") || strings.Contains(standard, "read_skill") {
		t.Fatal("standard assistant received guidance")
	}
	agent, err := guidance.AgentSection("Sales assistant", "Use a warm voice.\n\tAsk for missing prices.")
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Content: "system", Agent: agent}
	if got := system(in); !strings.Contains(got, agent) || strings.Contains(got, "read_skill") {
		t.Fatalf("profile with no skills = %q", got)
	}
	in.Skills = "- quote (yours): Quote. Prices.\n"
	got := system(in)
	platform, profile, index := strings.Index(got, "Reply in the language"), strings.Index(got, agent), strings.Index(got, skills.IndexPreamble+in.Skills)
	if platform < 0 || profile <= platform || index <= profile {
		t.Fatalf("section order = %q", got)
	}
	s.kill()
	s.start()
	omitted := map[string]string{"content": "system"}
	if after := system(omitted); after != got {
		t.Fatalf("sections changed at restart: %q", after)
	}
	if err := s.client.ClearGuidance(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if after := system(omitted); strings.TrimSpace(after) != strings.TrimSpace(standard) {
		t.Fatalf("reset left guidance: %q", after)
	}
	system(in)
	if after := system(Input{Content: "system"}); strings.TrimSpace(after) != strings.TrimSpace(standard) {
		t.Fatalf("an empty input left guidance: %q", after)
	}
}

func TestAgentGuidanceTransportBounds(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	full, err := guidance.AgentSection(strings.Repeat("🌍", 100), strings.Repeat("é", guidance.MaxInstructions/2))
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{full, strings.Repeat("é", guidance.MaxAgentBytes/2)} {
		sub, err := s.client.Submit(ctx, conv, Input{Content: "hello", Agent: agent})
		if err != nil {
			t.Fatal(err)
		}
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("wrapped guidance was refused: %+v, %v", settled, err)
		}
	}
	for _, bad := range []string{strings.Repeat("é", guidance.MaxAgentBytes/2) + "x", "\xff", "\x00", "\x1b", "\r", "\u0085"} {
		if _, err := s.client.Submit(ctx, conv, Input{Content: "x", Agent: bad}); err == nil {
			t.Errorf("accepted invalid guidance of length %d", len(bad))
		}
	}
}
