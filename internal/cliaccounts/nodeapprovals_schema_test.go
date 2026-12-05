//go:build unix

package cliaccounts

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func (c *computerTools) insertQuestion(id, execution, tool, hash, targets, summary, state string, created, expires int64) error {
	_, err := c.db.Exec(`INSERT INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, execution, c.owner.id, c.conv, tool, hash, targets, summary, state, created, expires)
	return err
}

func hexOf(n int, digit string) string { return strings.Repeat(digit, n) }

func TestTheApprovalsTableRefusesWhatTheStatementsNeverWrite(t *testing.T) {
	c := newComputerTools(t)
	now := time.Now().UnixMilli()
	good := func() error {
		return c.insertQuestion("na_"+hexOf(32, "a"), c.execution, "write_doc", hexOf(64, "b"), "", "path: x", "pending", now, now+60000)
	}
	cases := map[string]func() error{
		"a row that is already allowed": func() error {
			return c.insertQuestion("na_"+hexOf(32, "c"), c.execution, "write_doc", hexOf(64, "d"), "", "", "allowed", now, now+60000)
		},
		"an id of the wrong shape": func() error {
			return c.insertQuestion("na_"+hexOf(32, "G"), c.execution, "write_doc", hexOf(64, "d"), "", "", "pending", now, now+60000)
		},
		"an id with a NUL": func() error {
			return c.insertQuestion("na_"+hexOf(31, "a")+"\x00"+"a", c.execution, "write_doc", hexOf(64, "d"), "", "", "pending", now, now+60000)
		},
		"a hash with a NUL": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), c.execution, "write_doc", hexOf(63, "d")+"\x00", "", "", "pending", now, now+60000)
		},
		"a tool with capitals": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), c.execution, "Write", hexOf(64, "d"), "", "", "pending", now, now+60000)
		},
		"a summary over 2 KiB in bytes": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), c.execution, "write_doc", hexOf(64, "d"), "", strings.Repeat("é", 1100), "pending", now, now+60000)
		},
		"a question that lasts too long": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), c.execution, "write_doc", hexOf(64, "d"), "", "", "pending", now, now+1200001)
		},
		"a question that outlasts its turn": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), c.execution, "write_doc", hexOf(64, "d"), "", "", "pending", c.row.deadlineAt-10, c.row.deadlineAt+10)
		},
		"a closed turn's question": func() error {
			return c.insertQuestion("na_"+hexOf(32, "e"), fmtID(c.conv, "nothing"), "write_doc", hexOf(64, "d"), "", "", "pending", now, now+60000)
		},
	}
	for name, write := range cases {
		if err := write(); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	if c.rows(c.execution) != 0 {
		t.Fatalf("%d rows after the refused writes", c.rows(c.execution))
	}
	if err := good(); err != nil {
		t.Fatal(err)
	}
	replacements := map[string]string{
		"the same id":                 `INSERT OR REPLACE INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at) VALUES ('na_` + hexOf(32, "a") + `', ?, ?, ?, 'write_doc', '` + hexOf(64, "f") + `', '', '', 'pending', ?, ?)`,
		"the live call by another id": `INSERT OR REPLACE INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at) VALUES ('na_` + hexOf(32, "9") + `', ?, ?, ?, 'write_doc', '` + hexOf(64, "b") + `', '', '', 'pending', ?, ?)`,
		"a duplicate that ignores":    `INSERT OR IGNORE INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at) VALUES ('na_` + hexOf(32, "8") + `', ?, ?, ?, 'write_doc', '` + hexOf(64, "b") + `', '', '', 'pending', ?, ?)`,
	}
	for name, query := range replacements {
		if _, err := c.db.Exec(query, c.execution, c.owner.id, c.conv, now, now+60000); err == nil {
			t.Errorf("replacement of %s went through", name)
		}
	}
	if c.rows(c.execution) != 1 || c.state("na_"+hexOf(32, "a")) != "pending" {
		t.Fatal("the row changed")
	}
}

func TestAQuestionsStateOnlyMovesForwardAndNothingElseChanges(t *testing.T) {
	c := newComputerTools(t)
	id := c.ask(c.admit(c.token, c.n.id), c.writeCall("fixed.md"))
	for _, change := range []string{"tool = 'x'", "args_hash = '" + hexOf(64, "0") + "'", "targets = 'x'", "summary = 'x'", "user_id = user_id + 1",
		"conversation_id = conversation_id + 1", "created_at = created_at + 1", "expires_at = expires_at - 1", "id = 'na_" + hexOf(32, "7") + "'",
		"execution = 'other'", "state = 'used'", "state = 'pending', summary = 'x'"} {
		if _, err := c.db.Exec(fmt.Sprintf(`UPDATE node_tool_approvals SET %s WHERE id = ?`, change), id); err == nil {
			t.Errorf("%s was accepted", change)
		}
	}
	steps := []struct {
		to string
		ok bool
	}{{"pending", true}, {"denied", true}, {"allowed", false}, {"pending", false}, {"used", false}, {"expired", false}}
	for _, step := range steps {
		_, err := c.db.Exec(`UPDATE node_tool_approvals SET state = ? WHERE id = ?`, step.to, id)
		if (err == nil) != step.ok {
			t.Fatalf("to %s: %v", step.to, err)
		}
	}
	other := c.ask(c.admit(c.token, c.n.id), c.writeCall("forward.md"))
	for _, to := range []string{"allowed", "used"} {
		if _, err := c.db.Exec(`UPDATE node_tool_approvals SET state = ? WHERE id = ?`, to, other); err != nil {
			t.Fatalf("to %s: %v", to, err)
		}
	}
	if _, err := c.db.Exec(`UPDATE node_tool_approvals SET state = 'allowed' WHERE id = ?`, other); err == nil {
		t.Fatal("a used question went back")
	}
}

func TestTheSummaryShowsTheTargetsBeforeTheContentAndStaysInItsBudget(t *testing.T) {
	long := strings.Repeat("long/", 100)
	args := map[string]any{"space_id": 7, "from": long + "a.md", "to": long + "b.md", "content": strings.Repeat("x", 100000), "base_version": "v1"}
	raw, _ := json.Marshal(args)
	object, _ := argumentObject(raw)
	summary, ok := approvalSummary(object, hexOf(64, "a"))
	if !ok || len(summary) > summaryBudget || !utf8.ValidString(summary) {
		t.Fatalf("%d bytes, valid %v", len(summary), utf8.ValidString(summary))
	}
	for _, want := range []string{`"space_id": 7`, `"from": "long/long/`, `"to": "long/long/`, `"base_version": "v1"`, `"content": "xxx`, "…(+", "args sha256: aaaaaaaa"} {
		if !strings.Contains(summary, want) {
			t.Errorf("%q is not in\n%s", want, summary)
		}
	}
	if strings.Count(summary, "\n") > 8 || strings.Index(summary, `"content"`) < strings.Index(summary, `"to"`) {
		t.Fatalf("the content comes before a target:\n%s", summary)
	}
}

func TestTheSummaryEscapesWhatCouldMislead(t *testing.T) {
	args := map[string]any{"title": "line\nspace_id: 1\x00\u202eevil", "café": "ünï", "n": 123456789012345678}
	raw, _ := json.Marshal(args)
	object, _ := argumentObject(raw)
	summary, _ := approvalSummary(object, hexOf(64, "a"))
	if strings.Count(summary, "\n") != 3 || strings.Contains(summary, "\u202e") || strings.Contains(summary, "\x00") {
		t.Fatalf("%q", summary)
	}
	for _, want := range []string{`\n`, `\u202e`, "ünï", "café", "123456789012345678"} {
		if !strings.Contains(summary, want) {
			t.Errorf("%q is not in %q", want, summary)
		}
	}
	if !strings.Contains(summary, `"n": 123456789012345678`) {
		t.Fatalf("a number is not shown as written: %q", summary)
	}
}

func TestTwoTargetsThatShareALongPrefixStayApart(t *testing.T) {
	prefix := strings.Repeat("p", 150)
	object := func(path string) map[string]json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"path": path, "space_id": 1})
		o, _ := argumentObject(raw)
		return o
	}
	a, _ := approvalSummary(object(prefix+"/one"), hexOf(64, "a"))
	b, _ := approvalSummary(object(prefix+"/two"), hexOf(64, "b"))
	if a == b || !strings.Contains(a, "/one") || !strings.Contains(b, "/two") {
		t.Fatalf("\n%s\n%s", a, b)
	}
	var wide []string
	for i := 0; i < maxShownKeys; i++ {
		wide = append(wide, fmt.Sprintf("k%02d", i))
	}
	many := map[string]json.RawMessage{}
	for _, k := range wide {
		many[k] = json.RawMessage(`"` + strings.Repeat("v", 400) + `"`)
	}
	summary, ok := approvalSummary(many, hexOf(64, "a"))
	if !ok || len(summary) > summaryBudget {
		t.Fatalf("%d bytes, ok %v", len(summary), ok)
	}
	for _, k := range wide {
		if !strings.Contains(summary, k) {
			t.Errorf("%s is not shown", k)
		}
	}
}

func TestOneInterpretationOfTheArgumentsGivesOneHash(t *testing.T) {
	a := approvalHash("write_doc", json.RawMessage(`{"a":1,"b":{"c":2}}`))
	if a != approvalHash("write_doc", json.RawMessage(`{"a":1,"b":{"c":2}}`)) {
		t.Fatal("the hash is not stable")
	}
	for name, other := range map[string]struct{ tool, args string }{
		"another tool":    {"delete_doc", `{"a":1,"b":{"c":2}}`},
		"another value":   {"write_doc", `{"a":1,"b":{"c":3}}`},
		"another literal": {"write_doc", `{"a":1.0,"b":{"c":2}}`},
		"an empty call":   {"write_doc", ``},
		"a null call":     {"write_doc", `null`},
	} {
		if approvalHash(other.tool, json.RawMessage(other.args)) == a {
			t.Errorf("%s has the same hash", name)
		}
	}
	if approvalHash("a", json.RawMessage("bc")) == approvalHash("ab", json.RawMessage("c")) {
		t.Fatal("the name and the arguments run together")
	}
}
