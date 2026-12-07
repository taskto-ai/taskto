package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestTheRealServerPreviewsALoweredQuotaAgainstTheSpacesItKeeps(t *testing.T) {
	logs := captureLog(t)
	addr, _ := runMounted(t, mountedConfig(t, t.TempDir(), false))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	body := map[string]any{"changes": []map[string]any{{"name": "storage_quota_user", "value": "1GiB"}}}
	raw := c.expect(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/server-settings/impact", me.workspace), body)
	var reply struct {
		Over []struct {
			Setting string `json:"setting"`
			Unit    string `json:"unit"`
			Count   int    `json:"count"`
			Of      int    `json:"of"`
		} `json:"over"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Over) != 1 || reply.Over[0].Setting != "storage_quota_user" || reply.Over[0].Unit != "private_spaces" || reply.Over[0].Count != 0 || reply.Over[0].Of != 1 {
		t.Fatalf("%s", raw)
	}
}
