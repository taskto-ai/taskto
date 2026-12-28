package cliaccounts

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/speech"
)

func TestBothAgentsAreToldTheSameOfAReplyAndTheExampleIsDrawn(t *testing.T) {
	builtIn, err := os.ReadFile("../../agent/src/reply.ts")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(builtIn), "'"+replyNote+"'") {
		t.Errorf("the built-in agent isn't told %q", replyNote)
	}
	example := regexp.MustCompile(`\{"type":"chart".*?\]\}\]\}`).FindString(replyNote)
	if said := speech.Plain("```taskto-view\n"+example+"\n```", "en"); said != "chart omitted: Sales" {
		t.Errorf("the example %q is spoken as %q: the chat wouldn't draw it", example, said)
	}
	if len(replyNote) > 800 {
		t.Errorf("the note is %d bytes, sent with every turn", len(replyNote))
	}
}
