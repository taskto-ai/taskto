package agentrt

import (
	"net/http"
	"strings"
	"testing"
)

func TestTodaySection(t *testing.T) {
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

	if got := system(Input{Today: "2027-01-01", RequestID: "first"}); !strings.Contains(got, "Friday, 2027-01-01") {
		t.Fatalf("first day: %q", got)
	}
	if got := system(Input{Today: "2027-01-02"}); !strings.Contains(got, "Saturday, 2027-01-02") || strings.Contains(got, "2027-01-01") {
		t.Fatalf("next day: %q", got)
	}
	s.kill()
	s.start()
	retry, err := s.client.SubmitWithProof(ctx, conv, Input{Content: "system", Today: "2027-01-03", RequestID: "first"})
	if err != nil || retry.Created {
		t.Fatalf("retry = %+v, %v", retry, err)
	}
	var next SubmitResult
	if err := s.client.do(ctx, http.MethodPost, "/conversations/"+itoa(conv)+"/submit", map[string]string{"content": "system"}, &next); err != nil {
		t.Fatal(err)
	}
	if settled, err := s.client.Wait(ctx, next.SubmissionID); err != nil || settled.Status != "done" {
		t.Fatalf("wait = %+v, %v", settled, err)
	}
	if got := lastAssistant(t, s.client, conv); !strings.Contains(got, "Saturday, 2027-01-02") || strings.Contains(got, "2027-01-03") {
		t.Fatalf("retry after restart changed the day: %q", got)
	}
	if got := system(Input{}); strings.Contains(got, "<today>") || strings.Contains(got, "2027-01-02") {
		t.Fatalf("cleared: %q", got)
	}
}
