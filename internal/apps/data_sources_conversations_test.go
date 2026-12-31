package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/datasource"
)

type watchedConversations struct {
	datasource.ConversationReader
	onRead func()
}

func (w *watchedConversations) Recent(ctx context.Context, workspace, user int64, limit int) ([]conversations.Conversation, error) {
	if hook := w.onRead; hook != nil {
		w.onRead = nil
		hook()
	}
	return w.ConversationReader.Recent(ctx, workspace, user, limit)
}

type conversationWorld struct {
	*sourceWorld
	watch *watchedConversations
	agent int64
	now   time.Time
}

const allConversationValues = "recent,count_open,count_archived,by_day"

func newConversationWorld(t *testing.T) *conversationWorld {
	t.Helper()
	x := &conversationWorld{sourceWorld: &sourceWorld{world: newWorld(t)}, now: time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)}
	x.watch = &watchedConversations{ConversationReader: conversations.New(x.e.db, nil)}
	x.e.s.WithSources(datasource.Sources{Conversations: x.watch, Now: func() time.Time { return x.now }})
	return x
}

func (x *conversationWorld) conversation(owner *user, title string, ago time.Duration, archived bool) int64 {
	x.e.t.Helper()
	x.agent++
	at := x.now.Add(-ago).Format("2006-01-02T15:04:05.000Z")
	var archivedAt any
	if archived {
		archivedAt = at
	}
	var id int64
	if err := x.e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, created_at, updated_at, archived_at, usage_mark)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0) RETURNING id`, x.ws, owner.id, 7000+x.agent, title, at, at, archivedAt).Scan(&id); err != nil {
		x.e.t.Fatal(err)
	}
	return id
}

func (x *conversationWorld) publish(read ...string) App {
	x.e.t.Helper()
	d := example(x.e.t)
	d.DataSources = map[string]DataSourceSlot{"usage": {Kind: "conversations", Read: read}}
	rec := x.alice.do(http.MethodPost, appsPath(x.shared, ""), map[string]any{"name": "Work", "definition": d})
	expect(x.e.t, rec, http.StatusCreated)
	a := decode[App](x.e.t, rec)
	x.approved(a)
	expect(x.e.t, x.publishTry(x.alice, x.shared, a), http.StatusOK)
	return a
}

func titlesOf(t *testing.T, slot map[string]any) []string {
	t.Helper()
	items, _ := slot["recent"].([]any)
	out := []string{}
	for _, item := range items {
		out = append(out, item.(map[string]any)["title"].(string))
	}
	return out
}

func TestEachViewerSeesOnlyTheirOwnConversations(t *testing.T) {
	x := newConversationWorld(t)
	x.conversation(x.alice, "alice plan", time.Hour, false)
	x.conversation(x.alice, "alice done", 2*time.Hour, true)
	x.conversation(x.bob, "bob plan", 30*time.Minute, false)
	shared := x.conversation(x.alice, "alice shared with bob", 5*time.Minute, false)
	if _, err := x.e.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, shared, x.bob.id); err != nil {
		t.Fatal(err)
	}
	a := x.publish(strings.Split(allConversationValues, ",")...)

	type seen struct {
		titles         []string
		open, archived float64
	}
	want := map[*user]seen{
		x.alice: {[]string{"alice shared with bob", "alice plan"}, 2, 1},
		x.bob:   {[]string{"bob plan"}, 1, 0},
	}
	for u, w := range want {
		surfaces := map[string]map[string]any{"surface": x.surfaceValues(u, x.shared, a), "values": x.values(u, x.shared, a)}
		msgs, err := x.e.s.sourceMessages(context.Background(), x.shared, Actor{UserID: u.id, Agent: true, Via: "laptop"}, a.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(msgs)
		var round []map[string]any
		if err := json.Unmarshal(raw, &round); err != nil {
			t.Fatal(err)
		}
		surfaces["token"] = sourcesOf(t, round)
		for name, values := range surfaces {
			slot := usage(t, values)
			if got := titlesOf(t, slot); !slices.Equal(got, w.titles) {
				t.Errorf("user %d, %s: titles %v, want %v", u.id, name, got, w.titles)
			}
			if slot["count_open"] != w.open || slot["count_archived"] != w.archived {
				t.Errorf("user %d, %s: counts %v and %v, want %v and %v", u.id, name, slot["count_open"], slot["count_archived"], w.open, w.archived)
			}
		}
	}
}

func TestAConversationItemHoldsOnlyTheNamedFields(t *testing.T) {
	x := newConversationWorld(t)
	x.conversation(x.alice, "alice plan", time.Hour, false)
	a := x.publish("recent")
	slot := usage(t, x.values(x.alice, x.shared, a))
	items := slot["recent"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	keys := []string{}
	for key := range items[0].(map[string]any) {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"created_at", "id", "title", "updated_at"}) {
		t.Fatalf("an item has %v", keys)
	}
	if len(slot) != 1 {
		t.Fatalf("a slot that reads only recent holds %v", slot)
	}
}

func TestOnlyTheCountsASlotReadsAreSent(t *testing.T) {
	x := newConversationWorld(t)
	x.conversation(x.alice, "private title", time.Hour, false)
	a := x.publish("count_open")
	slot := usage(t, x.values(x.alice, x.shared, a))
	if len(slot) != 1 || slot["count_open"] != 1.0 {
		t.Fatalf("slot = %v", slot)
	}
	raw, _ := json.Marshal(slot)
	if strings.Contains(string(raw), "private title") {
		t.Fatalf("a title was sent to a slot that reads a count: %s", raw)
	}
}

func TestTheDailySeriesCountsTheLast30DaysOfCreatedConversations(t *testing.T) {
	x := newConversationWorld(t)
	x.conversation(x.alice, "today", time.Minute, false)
	x.conversation(x.alice, "today too", 2*time.Minute, true)
	x.conversation(x.alice, "last month", 40*24*time.Hour, false)
	x.conversation(x.bob, "bob today", time.Minute, false)
	a := x.publish("by_day")
	series := usage(t, x.values(x.alice, x.shared, a))["by_day"].(map[string]any)
	points := series["x"].([]any)
	if len(points) != 30 {
		t.Fatalf("%d days", len(points))
	}
	if last := points[29].(map[string]any)["key"]; last != x.now.Format("2006-01-02") {
		t.Fatalf("the series ends on %v", last)
	}
	line := series["series"].([]any)[0].(map[string]any)["values"].([]any)
	if line[29] != 2.0 {
		t.Fatalf("today has %v, want 2", line[29])
	}
	total := 0.0
	for _, v := range line {
		total += v.(float64)
	}
	if total != 2 {
		t.Fatalf("the window holds %v, want only today's two", total)
	}
}

func TestConversationValuesAreReadAgainAtEveryRelease(t *testing.T) {
	x := newConversationWorld(t)
	id := x.conversation(x.alice, "first title", time.Hour, false)
	a := x.publish("recent", "count_open")
	if got := titlesOf(t, usage(t, x.values(x.alice, x.shared, a))); !slices.Equal(got, []string{"first title"}) {
		t.Fatalf("before: %v", got)
	}
	if _, err := x.e.db.Exec(`UPDATE conversations SET title = 'second title', archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	slot := usage(t, x.values(x.alice, x.shared, a))
	if got := titlesOf(t, slot); len(got) != 0 || slot["count_open"] != 0.0 {
		t.Fatalf("after the change: %v and %v", got, slot)
	}
}

func TestAMemberWhoLostAccessWhileTheConversationsWereReadGetsNone(t *testing.T) {
	for name, lose := range map[string]func(x *conversationWorld) error{
		"removed from the space": func(x *conversationWorld) error {
			_, err := x.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.shared.ID, x.bob.id)
			return err
		},
		"disabled": func(x *conversationWorld) error {
			_, err := x.e.db.Exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, x.bob.id)
			return err
		},
		"left the workspace": func(x *conversationWorld) error {
			_, err := x.e.db.Exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, x.ws, x.bob.id)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newConversationWorld(t)
			x.conversation(x.bob, "bob only title", time.Hour, false)
			a := x.publish("recent")
			x.watch.onRead = func() {
				if err := lose(x); err != nil {
					t.Error(err)
				}
			}
			rec := x.bob.do(http.MethodGet, appPath(x.shared, a.ID, "/data-sources/values"), nil)
			if strings.Contains(rec.Body.String(), "bob only title") {
				t.Fatalf("a title was released after the access was lost: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func conversationsTable(path string, columns string, extra string) string {
	return fmt.Sprintf(`{"id":"recent-table","component":"Table","items":{"path":%q},"label":"Recent","columns":%s%s}`, path, columns, extra)
}

func withConversationSlot(read ...string) func(*Definition) {
	return func(d *Definition) {
		d.DataSources = map[string]DataSourceSlot{"work": {Kind: "conversations", Read: read}}
	}
}

func TestATableOverTheRecentConversationsIsAccepted(t *testing.T) {
	all := withConversationSlot("recent", "count_open")
	table := conversationsTable("/_sources/work/recent", `[{"field":"title","label":"Title"},{"field":"updated_at","label":"Updated"},{"field":"id","label":"Number"},{"field":"created_at","label":"Created"}]`, `,"sort":"updated_at","dir":"desc"`)
	checked, err := withTable(t, table, all)
	if err != nil {
		t.Fatalf("a table over the recent conversations: %v", err)
	}
	if !slices.Contains(checked.Requires, DataSourcesCapability) || !slices.Contains(checked.Requires, "component.Table") {
		t.Fatalf("requires %v", checked.Requires)
	}
}

func TestATableOverASourceListTakesOnlyTheListsFields(t *testing.T) {
	one := `[{"field":"title","label":"Title"}]`
	bad := map[string]struct {
		table  string
		change func(*Definition)
		want   string
	}{
		"a column the list does not have":    {conversationsTable("/_sources/work/recent", `[{"field":"owner","label":"Owner"}]`, ""), withConversationSlot("recent"), `"owner" is not a field of the list`},
		"a field of the app's own records":   {conversationsTable("/_sources/work/recent", `[{"field":"category","label":"Category"}]`, ""), withConversationSlot("recent"), `"category" is not a field of the list`},
		"a sort the list does not have":      {conversationsTable("/_sources/work/recent", one, `,"sort":"owner"`), withConversationSlot("recent"), `"owner" is not a field of the list`},
		"an open action":                     {conversationsTable("/_sources/work/recent", one, `,"open":"open_task"`), withConversationSlot("recent"), "no records to open"},
		"a slot the app does not declare":    {conversationsTable("/_sources/nothing/recent", one, ""), withConversationSlot("recent"), "not a value of one of the app's data sources"},
		"no slot at all":                     {conversationsTable("/_sources/work/recent", one, ""), nil, "not a value of one of the app's data sources"},
		"a list the slot does not read":      {conversationsTable("/_sources/work/recent", one, ""), withConversationSlot("count_open"), `does not read a list called "recent"`},
		"a number as the list":               {conversationsTable("/_sources/work/count_open", one, ""), withConversationSlot("count_open"), `does not read a list called "count_open"`},
		"a series as the list":               {conversationsTable("/_sources/work/by_day", one, ""), withConversationSlot("by_day"), `does not read a list called "by_day"`},
		"a path deeper than the list":        {conversationsTable("/_sources/work/recent/0", one, ""), withConversationSlot("recent"), `does not read a list called "recent/0"`},
		"the sources' own root":              {conversationsTable("/_sources", one, ""), withConversationSlot("recent"), `items must be {"path": "/items"}`},
		"items with another key as a source": {`{"id":"recent-table","component":"Table","items":{"path":"/_sources/work/recent","limit":5},"label":"R","columns":` + one + `}`, withConversationSlot("recent"), "must be a data binding"},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := withTable(t, tt.table, tt.change); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestASourceTableColumnIsNotTypedByTheSameNamedFieldOfTheRecords(t *testing.T) {
	table := conversationsTable("/_sources/work/recent", `[{"field":"title","label":"Title"}]`, "")
	d, err := withTable(t, table, withConversationSlot("recent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range d.withColumnTypes(d.Screens[0].Components) {
		if strings.Contains(string(raw), `"recent-table"`) && strings.Contains(string(raw), `"type"`) {
			t.Fatalf("a source table's column got the type of a field of the records: %s", raw)
		}
	}
}

func TestAChatWithAccountContentIsListedOnlyInItsOwnersSession(t *testing.T) {
	x := newConversationWorld(t)
	x.conversation(x.alice, "plain", time.Hour, false)
	mail := x.conversation(x.alice, "from a mail", time.Minute, false)
	if _, err := x.e.db.Exec(`UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?`, mail); err != nil {
		t.Fatal(err)
	}
	for session, want := range map[bool][]string{true: {"from a mail", "plain"}, false: {"plain"}} {
		got, err := datasource.Sources{Conversations: x.watch}.Read(t.Context(),
			datasource.Viewer{UserID: x.alice.id, WorkspaceID: x.ws, Session: session}, datasource.Conversations, []string{"recent"})
		if err != nil {
			t.Fatal(err)
		}
		titles := []string{}
		for _, item := range got["recent"].([]map[string]any) {
			titles = append(titles, item["title"].(string))
		}
		if !slices.Equal(titles, want) {
			t.Fatalf("session %v lists %v, want %v", session, titles, want)
		}
	}
}
