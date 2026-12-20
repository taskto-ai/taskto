package agentprofiles

import (
	"database/sql"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func fixture(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	run(t, d, `INSERT INTO users(id,email,name,password_hash) VALUES (1,'a@example.com','A','x'),(2,'b@example.com','B','x'),(3,'c@example.com','C','x'),(4,'d@example.com','D','x');
 INSERT INTO workspaces(id,name) VALUES(1,'First'),(2,'Second');
 INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,1,'admin'),(1,2,'member'),(1,3,'member'),(2,4,'admin');
 INSERT INTO spaces(id,workspace_id,kind,name) VALUES(5,1,'shared','Team'),(6,2,'shared','Other');

 INSERT INTO space_members(space_id,user_id,role) VALUES(5,1,'editor'),(5,2,'viewer');
 INSERT INTO conversations(id,workspace_id,owner_id,agent_id) VALUES (1,1,2,42);`)
	return d
}

func run(t *testing.T, d *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, d *sql.DB, q string, want int) {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM "+q).Scan(&n); err != nil || n != want {
		t.Fatalf("%s: got %d, want %d, err %v", q, n, want, err)
	}
}

const insertProfile = `INSERT INTO agent_profiles(workspace_id,scope,user_id,space_id,space_generation,created_by,name,title,description,instructions)
VALUES(?,?,?,?,?,1,'writer','Writer','Draft quotes','Use a table')`

func TestProfileOwnership(t *testing.T) {
	d := fixture(t)
	var gen int64
	if err := d.QueryRow("SELECT generation FROM spaces WHERE id=5").Scan(&gen); err != nil {
		t.Fatal(err)
	}
	reject := func(q string, args ...any) {
		t.Helper()
		if _, err := d.ExecContext(t.Context(), q, args...); err == nil {
			t.Fatalf("accepted %s %v", q, args)
		}
	}
	for _, owner := range [][]any{
		{1, "user", 4, nil, nil}, {1, "user", nil, nil, nil}, {1, "space", nil, 6, gen + 1}, {1, "space", nil, 5, gen + 1}, {1, "space", nil, 3, gen - 2}, {1, "workspace", 1, nil, nil}, {1, "space", 1, 5, gen},
	} {
		reject(insertProfile, owner...)
	}
	for _, owner := range [][]any{
		{1, "user", 1, nil, nil}, {1, "user", 2, nil, nil}, {1, "space", nil, 5, gen}, {1, "workspace", nil, nil, nil}, {2, "workspace", nil, nil, nil},
	} {
		run(t, d, insertProfile, owner...)
		reject(insertProfile, owner...)
	}
	reject("UPDATE agent_profiles SET user_id=3 WHERE user_id=1")
	reject("UPDATE agent_profiles SET workspace_id=2,name='changed' WHERE scope='workspace' AND workspace_id=1")
	reject("UPDATE agent_profiles SET scope='workspace', space_id=NULL,space_generation=NULL, name='changed' WHERE scope='space'")
	run(t, d, "DELETE FROM spaces WHERE id=5")
	run(t, d, "INSERT INTO spaces(id,workspace_id,kind,name) VALUES(5,1,'shared','New')")
	reject(insertProfile, 1, "space", nil, 5, gen)
	count(t, d, "agent_profiles WHERE scope='space'", 0)
	run(t, d, "DELETE FROM memberships WHERE user_id=1")
	count(t, d, "agent_profiles WHERE scope='user'", 1)
	run(t, d, "DELETE FROM spaces WHERE owner_id=1; DELETE FROM users WHERE id=1")
	count(t, d, "agent_profiles WHERE scope='workspace' AND created_by IS NULL", 2)
	run(t, d, "DELETE FROM workspaces WHERE id=1")
	count(t, d, "agent_profiles", 1)
}

func TestSnapshotLifecycle(t *testing.T) {
	d := fixture(t)
	run(t, d, insertProfile, 1, "user", 2, nil, nil)
	run(t, d, `INSERT INTO skills(workspace_id,scope,name,title,description,body) VALUES (1,'workspace','sa','A','A','A'),(1,'workspace','sb','B','B','B');
 INSERT INTO agent_profile_skills VALUES(1,2,0),(1,1,1);
 INSERT INTO conversation_agents(conversation_id,profile_id,scope,name,title,instructions,skills_mode,skill_ids)
 VALUES(1,1,'user','writer','Writer','Use a table','selected','[2,1]');
 DELETE FROM skills WHERE id=2`)
	for _, change := range []string{
		"UPDATE conversation_agents SET skills_mode='all'",
		"UPDATE conversation_agents SET skill_ids='[]'",
		"UPDATE conversation_agents SET instructions='changed'",
	} {
		if _, err := d.ExecContext(t.Context(), change); err == nil {
			t.Fatalf("changed captured guidance with %s", change)
		}
	}
	count(t, d, "agent_profile_skills WHERE skill_id=1 AND position=1", 1)
	count(t, d, "agent_profile_skills", 1)
	run(t, d, "DELETE FROM agent_profiles")
	count(t, d, "agent_profile_skills", 0)
	count(t, d, "conversation_agents WHERE profile_id IS NULL AND instructions='Use a table' AND skill_ids='[2,1]'", 1)
	run(t, d, "DELETE FROM conversations")
	count(t, d, "conversation_agents", 0)
}
