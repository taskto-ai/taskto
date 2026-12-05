package agenttools

import "testing"

func TestEachFlagAloneKeepsAToolOffComputers(t *testing.T) {
	for name, d := range map[string]Definition{
		"no_mcp":            {Name: "a", NoMCP: true},
		"conversation_only": {Name: "b", ConversationOnly: true},
		"no_token":          {Name: "c", NoToken: true},
	} {
		if d.OnComputers() {
			t.Errorf("%s alone left a tool on computers", name)
		}
	}
	if !(Definition{Name: "d"}).OnComputers() {
		t.Error("a tool with no flag is not on computers")
	}
}

func TestOfferedFollowsTheSurfaceItIsAskedFor(t *testing.T) {
	for _, tc := range []struct {
		name                string
		d                   Definition
		withBrowser, tokens bool
		want                bool
	}{
		{"a no_mcp tool is never offered", Definition{NoMCP: true}, true, false, false},
		{"a conversation-only tool is offered with the browser", Definition{ConversationOnly: true}, true, false, true},
		{"a conversation-only tool is not offered without it", Definition{ConversationOnly: true}, false, false, false},
		{"a no_token tool is offered to a conversation", Definition{NoToken: true}, false, false, true},
		{"a no_token tool is not offered to a token", Definition{NoToken: true}, false, true, false},
	} {
		if got := tc.d.Offered(tc.withBrowser, tc.tokens); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
