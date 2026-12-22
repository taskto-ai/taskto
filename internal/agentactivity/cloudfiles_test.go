package agentactivity

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestCloudFileUseIsCountedPerUseSourcePersonAndDay(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, c := range []struct {
		user, workspace int64
		use, source     string
		times           int
	}{
		{w.bob, w.ws, "read", "google_drive", 3},
		{w.bob, w.ws, "search", "google_drive", 2},
		{w.bob, w.ws, "list", "google_drive", 1},
		{w.bob, w.ws, "send", "google_drive", 1},
		{w.bob, w.ws, "read", "microsoft_files", 1},
		{w.cy, w.ws, "search", "microsoft_files", 4},
		{w.bob, w.other, "read", "google_drive", 7},
	} {
		for range c.times {
			if err := w.svc.CloudFile(ctx, c.workspace, c.user, c.use, c.source); err != nil {
				t.Fatalf("%+v: %v", c, err)
			}
		}
	}
	r := w.report("2026-12-18", "2026-12-18")
	bob := member(r, "bob")
	if len(bob.Days) != 1 {
		t.Fatalf("bob = %+v", bob)
	}
	want := []CloudFileCount{
		{Source: "google_drive", Listed: 1, Searched: 2, Read: 3, Sent: 1},
		{Source: "microsoft_files", Read: 1},
	}
	if !slices.Equal(bob.Days[0].CloudFiles, want) {
		t.Fatalf("bob's cloud files = %+v, want %+v", bob.Days[0].CloudFiles, want)
	}
	if got := member(r, "Cy").Days[0].CloudFiles; !slices.Equal(got, []CloudFileCount{{Source: "microsoft_files", Searched: 4}}) {
		t.Fatalf("cy's cloud files = %+v", got)
	}
	if len(bob.Days[0].Tools) != 0 || len(bob.Days[0].Denials) != 0 || len(bob.Days[0].Approvals) != 0 {
		t.Fatalf("a cloud file use was counted as something else: %+v", bob.Days[0])
	}
}

func TestAnotherWorkspacesCloudFileCountsAreNeverInTheReply(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dee@example.com', 'Dee', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, stranger)
	for _, user := range []int64{stranger, w.bob} {
		if err := w.svc.CloudFile(ctx, w.other, user, "read", "google_drive"); err != nil {
			t.Fatal(err)
		}
	}
	r := w.report("2026-12-18", "2026-12-18")
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Members {
		if m.ID == stranger {
			t.Fatalf("a member of another workspace is in the reply: %s", raw)
		}
		for _, d := range m.Days {
			if len(d.CloudFiles) != 0 {
				t.Fatalf("another workspace's cloud file counts are in the reply: %s", raw)
			}
		}
	}
	if len(r.Workspace.Days) != 0 {
		t.Fatalf("another workspace's counts are in the workspace bucket: %s", raw)
	}
	theirs, err := w.svc.View(ctx, w.other, w.bob, "2026-12-18", "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	if got := member(theirs, "Dee").Days; len(got) != 1 || !slices.Equal(got[0].CloudFiles, []CloudFileCount{{Source: "google_drive", Read: 1}}) {
		t.Fatalf("the other workspace's own admin sees = %+v", got)
	}
}

func TestOnlyAKnownUseOfAKnownSourceIsCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for label, err := range map[string]error{
		"an integration's name": w.svc.CloudFile(ctx, w.ws, w.bob, "read", "Team Drive"),
		"a file name":           w.svc.CloudFile(ctx, w.ws, w.bob, "read", "Q4 plan.docx"),
		"a file reference":      w.svc.CloudFile(ctx, w.ws, w.bob, "read", "drive:7:abc"),
		"another provider":      w.svc.CloudFile(ctx, w.ws, w.bob, "read", "stripe"),
		"an unknown use":        w.svc.CloudFile(ctx, w.ws, w.bob, "download", "google_drive"),
		"a query as a use":      w.svc.CloudFile(ctx, w.ws, w.bob, "quarterly numbers", "google_drive"),
		"nobody":                w.svc.CloudFile(ctx, w.ws, 0, "read", "google_drive"),
		"no workspace":          w.svc.CloudFile(ctx, 0, w.bob, "read", "google_drive"),
	} {
		if !errors.Is(err, errInvalid) {
			t.Errorf("%s = %v", label, err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily`); n != 0 {
		t.Fatalf("%d rows from refused counters", n)
	}
	for name, q := range map[string]string{
		"a file name as a source": `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, '2026-12-18', 'file_read', 'Q4 plan.docx', 1)`,
		"an unknown file use":     `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, '2026-12-18', 'file_download', 'google_drive', 1)`,
	} {
		if _, err := w.db.Exec(q, w.bob, w.ws); err == nil {
			t.Errorf("the table stored %s", name)
		}
	}
}
