package accountdeletion

import (
	"context"
	"strings"
	"testing"
)

func TestPurgeEndsThePersonsOAuthConnectionsAndOnlyTheirs(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	integration := exec(t, w.db, `INSERT INTO integrations (workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
		VALUES (?, ?, 'files_test', 'drive', 'Drive', 'live', 1, '["XXX"]')`, w.ws, strings.Repeat("a", 32))
	mine, hers := strings.Repeat("sealed-of-the-leaver-", 3), strings.Repeat("sealed-of-carol-", 3)
	connect := func(user int64, subject, sealed string) {
		id := exec(t, w.db, `INSERT INTO integration_connections (integration_id, user_id, subject) VALUES (?, ?, ?)`, integration, user, subject)
		exec(t, w.db, `INSERT INTO integration_connection_tokens (connection_id, sealed) VALUES (?, ?)`, id, []byte(sealed))
	}
	connect(w.leaver, "subject-of-the-leaver", mine)
	connect(w.carol, "subject-of-carol", hers)

	w.deleteAccount()
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatalf("purge: %v", err)
	}

	if n := w.count(`SELECT count(*) FROM integration_connections WHERE user_id = ?`, w.leaver); n != 0 {
		t.Fatalf("%d connections of the deleted person remain", n)
	}
	if found := w.everythingAbout(mine); len(found) != 0 {
		t.Fatalf("the deleted person's sealed tokens remain in %v", found)
	}
	if found := w.everythingAbout("subject-of-the-leaver"); len(found) != 0 {
		t.Fatalf("the deleted person's account id remains in %v", found)
	}
	if n := w.count(`SELECT count(*) FROM integration_connections c JOIN integration_connection_tokens t ON t.connection_id = c.id
		WHERE c.user_id = ?`, w.carol); n != 1 {
		t.Fatalf("another person's connection was touched: %d left", n)
	}
	if n := w.count(`SELECT count(*) FROM integrations WHERE id = ?`, integration); n != 1 {
		t.Fatal("the workspace's integration went with the person")
	}
}
