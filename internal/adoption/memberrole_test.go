package adoption_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/adoption"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestTheAdminCheckAnswersAsAuthMemberRoleDoes(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := d.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	user := func(email string, disabled bool) int64 {
		if disabled {
			return scalar(`INSERT INTO users (email, name, password_hash, disabled_at) VALUES (?, 'U', 'x', '2026-01-01T00:00:00.000Z') RETURNING id`, email)
		}
		return scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, 'U', 'x') RETURNING id`, email)
	}
	join := func(ws, u int64, role string) {
		t.Helper()
		if _, err := d.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?)`, ws, u, role); err != nil {
			t.Fatal(err)
		}
	}
	one := scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	two := scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	admin, member, disabled, stranger, otherAdmin := user("a@example.com", false), user("m@example.com", false), user("d@example.com", true), user("s@example.com", false), user("o@example.com", false)
	join(one, admin, "admin")
	join(one, member, "member")
	join(one, disabled, "admin")
	join(two, otherAdmin, "admin")
	cases := []struct {
		name  string
		ws    int64
		actor int64
	}{
		{"an admin", one, admin},
		{"a member", one, member},
		{"a disabled admin", one, disabled},
		{"a stranger", one, stranger},
		{"the admin of another workspace only", one, otherAdmin},
		{"the same person in their own workspace", two, otherAdmin},
		{"a workspace that does not exist", one + two + 100, admin},
		{"a user that does not exist", one, one + two + 100},
	}
	for _, c := range cases {
		role, ok, err := auth.MemberRole(ctx, d, c.ws, c.actor)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := ok && role == auth.RoleAdmin
		got := adoption.StillAdmin(ctx, queryer{d}, c.ws, c.actor) == nil
		if got != want {
			t.Errorf("%s: the adoption check says admin = %v, auth.MemberRole says %v", c.name, got, want)
		}
	}
}

type queryer struct{ db *sql.DB }

func (q queryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(ctx, query, args...)
}
