package agentrt

import (
	"encoding/json"
	"strconv"
	"testing"
)

func TestFirstInputsReadsOldestTypedMessage(t *testing.T) {
	s := startSidecar(t)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []Input{
		{Content: "expanded text", Entry: &InputEntry{Kind: "taskto.input", Data: json.RawMessage(`{"v":1,"author":7,"text":"first question"}`)}},
		{Content: "second question"},
	} {
		sub, err := s.client.Submit(ctx, conv, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.client.Wait(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.client.FirstInputs(ctx, []int64{conv})
	if err != nil || got[strconv.FormatInt(conv, 10)] != "first question" {
		t.Fatalf("first input = %v, %v", got, err)
	}
}
