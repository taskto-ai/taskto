package datasource

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/quota"
)

func reader(usage quota.SpaceUsage, found bool, err error) Sources {
	return Sources{Storage: func(_ context.Context, workspaceID, userID int64) (quota.SpaceUsage, bool, error) {
		if workspaceID != 7 || userID != 9 {
			return quota.SpaceUsage{}, false, errors.New("asked for another viewer")
		}
		return usage, found, err
	}}
}

func TestStorageUsageMapsTheViewersSpace(t *testing.T) {
	got, err := reader(quota.SpaceUsage{Total: 3 << 20, Limit: 12 << 20, KnowledgeVersioned: 1 << 20, KnowledgeUnversioned: 1 << 20, Attachments: 1 << 20}, true, nil).
		Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, StorageUsage,
			[]string{"used_bytes", "quota_bytes", "used_mb", "quota_mb", "used_percent"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"used_bytes": int64(3 << 20), "quota_bytes": int64(12 << 20), "used_mb": 3.0, "quota_mb": 12.0, "used_percent": 25.0}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
}

func TestOnlyTheRequestedValuesAreReturnedAndAnUnlimitedQuotaHasNoPercent(t *testing.T) {
	got, err := reader(quota.SpaceUsage{Total: 5 << 20}, true, nil).
		Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, StorageUsage, []string{"used_mb", "used_percent"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["used_mb"] != 5.0 {
		t.Fatalf("got %v, want only used_mb", got)
	}
}

func TestWhatCannotBeReadIsUnavailable(t *testing.T) {
	v := Viewer{UserID: 9, WorkspaceID: 7}
	for name, c := range map[string]struct {
		s       Sources
		kind    Kind
		outputs []string
	}{
		"no source wired":   {Sources{}, StorageUsage, []string{"used_bytes"}},
		"no private space":  {reader(quota.SpaceUsage{}, false, nil), StorageUsage, []string{"used_bytes"}},
		"an unknown kind":   {reader(quota.SpaceUsage{}, true, nil), Kind("weather"), []string{"used_bytes"}},
		"an unknown output": {reader(quota.SpaceUsage{}, true, nil), StorageUsage, []string{"used_cats"}},
		"a failing source":  {reader(quota.SpaceUsage{}, true, errors.New("boom")), StorageUsage, []string{"used_bytes"}},
	} {
		if _, err := c.s.Read(context.Background(), v, c.kind, c.outputs); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := (Sources{}).Read(context.Background(), v, StorageUsage, []string{"used_bytes"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no source wired: %v", err)
	}
}

type fakeConversations struct {
	recent   []conversations.Conversation
	byDay    map[string]int
	err      error
	asked    []string
	since    time.Time
	viewer   [2]int64
	limit    int
	archived int
}

func (f *fakeConversations) Recent(_ context.Context, workspace, user int64, limit int) ([]conversations.Conversation, error) {
	f.asked = append(f.asked, "recent")
	f.viewer, f.limit = [2]int64{workspace, user}, limit
	return f.recent, f.err
}

func (f *fakeConversations) RecentForToken(ctx context.Context, workspace, user int64, limit int) ([]conversations.Conversation, error) {
	return f.Recent(ctx, workspace, user, limit)
}

func (f *fakeConversations) Counts(_ context.Context, workspace, user int64, since time.Time) (int, int, map[string]int, error) {
	f.asked = append(f.asked, "counts")
	f.viewer, f.since = [2]int64{workspace, user}, since
	return len(f.recent), f.archived, f.byDay, f.err
}

func conversationReader(f *fakeConversations) Sources {
	return conversationReaderAt(f, time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC))
}

func conversationReaderAt(f *fakeConversations, now time.Time) Sources {
	return Sources{Conversations: f, Now: func() time.Time { return now }}
}

func TestConversationsGivesOnlyTheNamedItemFieldsOfTheViewersOwn(t *testing.T) {
	f := &fakeConversations{recent: []conversations.Conversation{
		{ID: 5, WorkspaceID: 7, Title: "Plan", CreatedAt: "2026-11-28T10:00:00.000Z", UpdatedAt: "2026-11-29T10:00:00.000Z", CLIPermissions: "allow_all", Owner: conversations.Person{ID: 9, Name: "Ana"}},
	}}
	got, err := conversationReader(f).Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, Conversations, []string{"recent"})
	if err != nil {
		t.Fatal(err)
	}
	items := got["recent"].([]map[string]any)
	want := map[string]any{"id": int64(5), "title": "Plan", "updated_at": "2026-11-29T10:00:00.000Z", "created_at": "2026-11-28T10:00:00.000Z"}
	if len(items) != 1 || len(items[0]) != len(want) {
		t.Fatalf("items = %v", items)
	}
	for k, v := range want {
		if items[0][k] != v {
			t.Errorf("%s = %v, want %v", k, items[0][k], v)
		}
	}
	if f.viewer != [2]int64{7, 9} || f.limit != 20 {
		t.Fatalf("asked for %v with limit %d", f.viewer, f.limit)
	}
	if len(got) != 1 {
		t.Fatalf("got %v, want only recent", got)
	}
}

func TestOnlyWhatIsReadIsAskedOf(t *testing.T) {
	for name, c := range map[string]struct {
		outputs []string
		asked   []string
	}{
		"a list":  {[]string{"recent"}, []string{"recent"}},
		"a count": {[]string{"count_open"}, []string{"counts"}},
		"a chart": {[]string{"by_day"}, []string{"counts"}},
		"all":     {[]string{"recent", "count_archived", "by_day"}, []string{"recent", "counts"}},
	} {
		f := &fakeConversations{}
		if _, err := conversationReader(f).Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, Conversations, c.outputs); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.asked, c.asked) {
			t.Errorf("%s: asked %v, want %v", name, f.asked, c.asked)
		}
	}
}

func TestTheDailySeriesEndsTodayAndHoldsThirtyDays(t *testing.T) {
	west := time.FixedZone("west", -5*60*60)
	local := time.Date(2026, 11, 29, 21, 0, 0, 0, west)
	if local.Format("2006-01-02") == local.UTC().Format("2006-01-02") {
		t.Fatal("the local date and the UTC date must differ for this test to tell them apart")
	}
	f := &fakeConversations{byDay: map[string]int{"2026-11-30": 2, "2026-11-02": 1, "2026-11-01": 5}, archived: 3}
	got, err := conversationReaderAt(f, local).Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, Conversations, []string{"by_day", "count_archived"})
	if err != nil {
		t.Fatal(err)
	}
	if f.since != time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) || f.since.Location() != time.UTC {
		t.Fatalf("counted from %v", f.since)
	}
	series := got["by_day"].(map[string]any)
	days := series["x"].([]map[string]any)
	values := series["series"].([]map[string]any)[0]["values"].([]float64)
	if len(days) != 30 || len(values) != 30 {
		t.Fatalf("%d days and %d values", len(days), len(values))
	}
	if days[0]["key"] != "2026-11-01" || days[29]["key"] != "2026-11-30" || days[29]["label"] != "2026-11-30" {
		t.Fatalf("from %v to %v", days[0], days[29])
	}
	if values[0] != 5 || values[1] != 1 || values[2] != 0 || values[29] != 2 {
		t.Fatalf("values = %v", values)
	}
	if got["count_archived"] != 3 {
		t.Fatalf("archived = %v", got["count_archived"])
	}
}

func TestConversationsThatCannotBeReadAreUnavailable(t *testing.T) {
	v := Viewer{UserID: 9, WorkspaceID: 7}
	if _, err := (Sources{}).Read(context.Background(), v, Conversations, []string{"recent"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no reader wired: %v", err)
	}
	if _, err := conversationReader(&fakeConversations{err: errors.New("boom")}).Read(context.Background(), v, Conversations, []string{"count_open"}); err == nil {
		t.Error("a failing reader gave values")
	}
	if _, err := conversationReader(&fakeConversations{}).Read(context.Background(), v, Conversations, []string{"messages"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a value the kind does not have: %v", err)
	}
}

func TestEveryListOutputNamesItsFieldsAndNothingElseDoes(t *testing.T) {
	for kind, spec := range Specs() {
		for output, fields := range spec.Items {
			if spec.Outputs[output] != "list" || len(fields) == 0 {
				t.Errorf("%s: %s has fields but is a %q", kind, output, spec.Outputs[output])
			}
		}
		for output, typ := range spec.Outputs {
			if typ == "list" && len(spec.Items[output]) == 0 {
				t.Errorf("%s: the list %s names no fields", kind, output)
			}
		}
	}
}

func TestNoServiceWiredIsNoReader(t *testing.T) {
	s := For(Services{})
	if s.Storage != nil || s.Conversations != nil {
		t.Fatalf("services that are not there gave readers: %+v", s)
	}
	if _, err := s.Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, Conversations, []string{"count_open"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("read with no conversations: %v", err)
	}
}
