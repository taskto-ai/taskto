package apps

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func sendDefinition(t *testing.T) Definition {
	t.Helper()
	d := inboxDef(t)
	d.Actions["reply"] = Action{Kind: ActionUpdate, Effects: []Effect{{Kind: EffectSendMessage, Integration: "inbox", ToField: "sender", ChannelField: "channel", TextField: "body", SentAtField: "sent"}}}
	return d
}

func TestSendMessageContractAndGuards(t *testing.T) {
	d := sendDefinition(t)
	if _, err := d.Check(); err != nil {
		t.Fatal(err)
	}
	c := d.contract("inbox")
	if !slices.Equal(c.Operations, []string{"receive", "send"}) || !slices.Equal(c.Sends, []string{"body", "channel", "sender"}) || len(c.Messages) != 1 || c.Messages[0].MaxLength != 20 {
		t.Fatalf("contract: %+v", c)
	}
	if err := d.checkSendAvailable(); err == nil {
		t.Fatal("send was enabled")
	}
	if _, err := enqueueEffects(context.Background(), nil, Actor{}, 0, 0, d, "reply", d.Actions["reply"], applied{}); err == nil {
		t.Fatal("send was enqueued")
	}
	raw, err := json.Marshal(inboxDef(t).contract("inbox"))
	if err != nil || strings.Contains(string(raw), `"messages":`) {
		t.Fatalf("legacy contract changed: %s, %v", raw, err)
	}
	original := c.Hash()
	a := d.Actions["reply"]
	a.Effects[0].TextField = "subject"
	d.Actions["reply"] = a
	if d.contract("inbox").Hash() == original {
		t.Fatal("text change retained approval")
	}
}

func TestSendMessageContractBindsTimestampToAction(t *testing.T) {
	d := sendDefinition(t)
	first := d.Actions["reply"].Effects[0]
	second := first
	second.SentAtField = ""
	d.Actions["reply_again"] = Action{Kind: ActionUpdate, Effects: []Effect{second}}
	original := d.contract("inbox").Hash()

	d.Actions["reply"].Effects[0].SentAtField = ""
	d.Actions["reply_again"].Effects[0].SentAtField = first.SentAtField
	if d.contract("inbox").Hash() == original {
		t.Fatal("moving the timestamp write to another action retained approval")
	}
}

func TestSendMessageRejectsInvalidFields(t *testing.T) {
	for name, change := range map[string]func(*Effect){
		"recipient provenance": func(e *Effect) { e.ToField = "name" },
		"channel provenance":   func(e *Effect) { e.ChannelField = "sender" },
		"slot":                 func(e *Effect) { e.Integration = "other" },
		"text limit":           func(e *Effect) { e.TextField = "missing" },
		"timestamp":            func(e *Effect) { e.SentAtField = "files" },
		"condition":            func(e *Effect) { e.When = &Rule{Field: "missing", Op: "eq", Value: "x"} },
	} {
		t.Run(name, func(t *testing.T) {
			d := sendDefinition(t)
			a := d.Actions["reply"]
			change(&a.Effects[0])
			d.Actions["reply"] = a
			if _, err := d.Check(); err == nil {
				t.Fatal("accepted invalid effect")
			}
		})
	}
}
