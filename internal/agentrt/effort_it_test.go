package agentrt

import (
	"strings"
	"testing"
)

func TestTheSidecarTakesTheEffortsAndRefusesOthers(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"low", "medium", "high", ""} {
		sub, err := s.client.Submit(ctx, conv, Input{Content: "hello", Effort: effort})
		if err != nil {
			t.Fatalf("effort %q: %v", effort, err)
		}
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("effort %q: wait = %+v, %v", effort, settled, err)
		}
	}
	for _, bad := range []string{"extreme", "xhigh", "HIGH", "off", "default"} {
		if _, err := s.client.Submit(ctx, conv, Input{Content: "hello", Effort: bad}); err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("effort %q: %v", bad, err)
		}
	}
	s.kill()
	s.start()
	sub, err := s.client.Submit(ctx, conv, Input{Content: "after a restart", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
		t.Fatalf("after a restart: wait = %+v, %v", settled, err)
	}
}
