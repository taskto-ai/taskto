package db

import (
	"path/filepath"
	"testing"
)

func TestChildOriginUpgradeKeepsAppAndRoutineConversations(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), FileName))
	ctx := t.Context()
	prior := upTo(t, 157)
	if _, err := migrate(ctx, db, prior); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id,email,name,password_hash) VALUES (1,'a@example.com','A','x');
		INSERT INTO workspaces(id,name) VALUES (1,'Team');
		INSERT INTO conversations (id,workspace_id,owner_id,agent_id,origin,origin_kind,origin_submission)
		VALUES (1,1,1,1,'a','app',7),(2,1,1,2,'b','routine',8),(3,1,1,3,NULL,NULL,NULL)`); err != nil {
		t.Fatal(err)
	}
	const file = "0159_conversation_children.sql"
	prior[file] = upTo(t, 159)[file]
	if _, err := migrate(ctx, db, prior); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := db.QueryRow(`SELECT count(*) FROM conversations WHERE
		(origin='a' AND origin_kind='app' AND origin_submission=7) OR
		(origin='b' AND origin_kind='routine' AND origin_submission=8) OR
		(origin IS NULL AND origin_kind IS NULL AND origin_submission IS NULL)`).Scan(&kept); err != nil || kept != 3 {
		t.Fatalf("kept %d, %v", kept, err)
	}
	if _, err := db.Exec("UPDATE conversations SET origin_kind='child' WHERE id=1"); err == nil {
		t.Fatal("changed an existing origin")
	}
}
