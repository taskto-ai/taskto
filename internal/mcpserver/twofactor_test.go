package mcpserver

import (
	"net/http"
	"testing"
)

func TestATokenOfAMemberWhoMustEnrolTwoFactorIsRefusedUntilTheyDo(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`UPDATE workspaces SET require_two_factor = 1 WHERE id = ?`, f.wsA); err != nil {
		t.Fatal(err)
	}

	if got := rpc(t, f.endpoint, tokenA, "tools/list", map[string]any{}).Code; got != http.StatusForbidden {
		t.Fatalf("unenrolled member's token = %d, want 403", got)
	}
	if got := rpc(t, f.endpoint, tokenB, "tools/list", map[string]any{}).Code; got != http.StatusOK {
		t.Fatalf("a token of a workspace with no requirement = %d, want 200", got)
	}

	if _, err := f.db.Exec(`INSERT INTO user_totp (user_id, secret, enabled_at) VALUES (?, x'00', '2026-01-01T00:00:00.000Z')`, f.userA); err != nil {
		t.Fatal(err)
	}
	if got := rpc(t, f.endpoint, tokenA, "tools/list", map[string]any{}).Code; got != http.StatusOK {
		t.Fatalf("enrolled member's token = %d, want 200", got)
	}
}
