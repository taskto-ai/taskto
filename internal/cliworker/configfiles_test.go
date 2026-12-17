package cliworker

import (
	"strings"
	"testing"
)

func TestConfigFilesHoldTheApprovalHookOfEachCLI(t *testing.T) {
	approve := []string{`C:\a\t.exe`, ApproveArg, `C:\a\s.sock`, "grok"}
	plain := func(args []string) string { return strings.Join(args, " ") }
	files, err := configFiles(Grok, Overrides{}, "", nil, &Tools{URL: "http://127.0.0.1:1/mcp"}, approve, plain)
	if err != nil || len(files) != 1 || files[0].name != "config.toml" {
		t.Fatal(files, err)
	}
	for _, want := range []string{"failClosed = true", `command = "C:\\a\\t.exe"`, "[mcp_servers.taskto]"} {
		if !strings.Contains(string(files[0].data), want) {
			t.Fatal("missing", want, string(files[0].data))
		}
	}
	approve[3] = "codex"
	files, err = configFiles(Codex, Overrides{}, "", nil, nil, approve, plain)
	if err != nil || len(files) != 2 || files[0].name != "hooks.json" || files[1].name != "config.toml" {
		t.Fatal(files, err)
	}
	if !strings.Contains(string(files[1].data), `approval_policy = "never"`) || !strings.Contains(string(files[0].data), `C:\\a\\t.exe cli-approve C:\\a\\s.sock codex`) {
		t.Fatal(string(files[0].data), string(files[1].data))
	}
	files, err = configFiles(Codex, Overrides{}, "", nil, nil, nil, plain)
	if err != nil || strings.Contains(string(files[0].data), "PreToolUse") {
		t.Fatal("a hook with no approver", string(files[0].data), err)
	}
}
