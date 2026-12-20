package guidance

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/skills"
)

func TestAgentSection(t *testing.T) {
	full := strings.Repeat("é", MaxInstructions/2)
	agent, err := AgentSection(strings.Repeat("🌍", 100), full)
	if err != nil || len(agent) > MaxAgentBytes || !strings.HasSuffix(agent, full) {
		t.Fatalf("wrapped length = %d, error = %v", len(agent), err)
	}
	for _, phrase := range []string{"User guidance", "direct requests take priority", "tools, permissions, safety rules and approval requirements stay the same"} {
		if !strings.Contains(agent, phrase) {
			t.Errorf("missing %q", phrase)
		}
	}
	for _, bad := range []string{full + "a", "\x00", "\x1b", "\x7f", "\u0085", "\xff"} {
		if got, err := AgentSection("Sales assistant", bad); err == nil || got != "" {
			t.Errorf("accepted invalid instructions of length %d", len(bad))
		}
	}
	if got, err := AgentSection("Sales", "a\r\nb\rc"); err != nil || !strings.HasSuffix(got, "a\nb\nc") {
		t.Fatal("Markdown line endings were not normalized")
	}
	for _, bad := range []string{"a\nb", "a\tb", "\x00", "\xff", strings.Repeat("x", 101)} {
		if _, err := AgentSection(bad, "ok"); err == nil {
			t.Error("accepted an invalid title")
		}
	}
}

func TestGuidanceSections(t *testing.T) {
	agent, err := AgentSection("Sales assistant", "Use a warm voice.\n\tAsk for missing prices.")
	if err != nil {
		t.Fatal(err)
	}
	const index = "- quote (yours): Quote. Prices.\n"
	for sections, want := range map[Sections]string{
		{}:                            "",
		{Skills: index}:               skills.IndexPreamble + index + "\n",
		{Agent: agent}:                agent + "\n\n",
		{Agent: agent, Skills: index}: agent + "\n\n" + skills.IndexPreamble + index + "\n",
	} {
		if got := sections.Block(); got != want {
			t.Errorf("block = %q, want %q", got, want)
		}
	}
}
