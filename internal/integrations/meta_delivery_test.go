package integrations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
)

func TestMetaDeliveryToApprovedApp(t *testing.T) {
	e := newEnvWith(t, Options{PublicURL: hookOrigin})
	accounts := auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	spaces := access.New(e.db, accounts)
	appSvc := apps.New(e.db, spaces).WithPlatform(apps.Platform{ProviderKinds: func(p string) []string {
		if p == "meta" {
			return []string{"messages"}
		}
		return nil
	}})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	spaces.Routes(mux)
	e.svc.Routes(mux, accounts, spaces)
	e.svc.HookRoutes(mux)
	appSvc.Routes(mux)
	appSvc.ApprovalRoutes(mux, accounts)
	e.h = accounts.ClientAddr(auth.CSRF(mux))
	owner, ws := e.setup()
	space := e.privateSpace(owner, ws)
	secret := strings.Repeat("0123456789abcdef", 2)
	in := e.create(owner, ws, map[string]any{"provider": "meta", "name": "whatsapp", "settings": map[string]string{"whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": secret}})
	if _, err := e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, in.ID, space); err != nil {
		t.Fatal(err)
	}
	var def any
	if err := json.Unmarshal([]byte(`{"components":[{"id":"root","component":"Text","text":"Inbox"}],"collection":{"fields":[{"name":"sender","type":"string"},{"name":"body","type":"string"}]},"actions":{"add":{"kind":"insert"}},"integrations":{"inbox":{"kind":"messages","on":{"message.received":{"set":{"sender":{"from":"from_address"},"body":{"from":"body"}}}}}}}`), &def); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps", ws, space)
	rec := owner.do(http.MethodPost, base, map[string]any{"name": "Inbox", "definition": def})
	expect(t, rec, http.StatusCreated)
	app := decode[apps.App](t, rec)
	path := fmt.Sprintf("%s/%d", base, app.ID)
	rec = owner.do(http.MethodGet, path+"/integrations", nil)
	expect(t, rec, http.StatusOK)
	status := decode[apps.IntegrationStatus](t, rec)
	rec = owner.do(http.MethodPost, path+"/integrations/inbox/request", map[string]any{"contract_hash": status.Slots[0].ContractHash})
	expect(t, rec, http.StatusOK)
	approval := decode[apps.IntegrationApproval](t, rec)
	expect(t, owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/integration-approvals/%d/approve", ws, approval.ID), map[string]any{"integration_id": in.ID}), http.StatusOK)
	expect(t, owner.do(http.MethodPost, path+"/publish", map[string]any{"version": app.Version, "acknowledge": []any{}}), http.StatusOK)
	e.svc.UseMessages(appSvc, appSvc)
	body := fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"messages":[{"id":"wamid.one","from":"15551234567","timestamp":"%d","type":"text","text":{"body":"hello"}}]}}]}]}`, time.Now().Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, strings.TrimPrefix(*in.WebhookURL, hookOrigin), strings.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", sig)
		res := httptest.NewRecorder()
		e.h.ServeHTTP(res, req)
		expect(t, res, http.StatusOK)
		e.svc.drainMessages(context.Background())
	}
	var count int
	var data string
	if err := e.db.QueryRow(`SELECT count(*), coalesce(max(data),'') FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&count, &data); err != nil || count != 1 || !strings.Contains(data, "hello") {
		t.Fatalf("rows %d %s: %v", count, data, err)
	}
	expect(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), map[string]any{"settings": map[string]string{"whatsapp_phone_number_id": "12345", "instagram_account_id": "67890", "graph_version": MetaGraphVersion}}), http.StatusOK)
	body = fmt.Sprintf(`{"object":"instagram","entry":[{"id":"67890","messaging":[{"sender":{"id":"55555"},"timestamp":%d,"message":{"mid":"ig.one","text":"instagram hello"}},{"sender":{"id":"55555"},"timestamp":%d,"message":{"mid":"ig.echo","is_echo":true}}]}]}`, time.Now().UnixMilli(), time.Now().UnixMilli())
	mac = hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, strings.TrimPrefix(*in.WebhookURL, hookOrigin), strings.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		res := httptest.NewRecorder()
		e.h.ServeHTTP(res, req)
		expect(t, res, http.StatusOK)
	}
	expectCode(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), map[string]any{"settings": map[string]string{"whatsapp_phone_number_id": "12345", "instagram_account_id": "99999", "graph_version": MetaGraphVersion}}), http.StatusBadRequest, "integration_setting_invalid")
	e.svc.drainMessages(context.Background())
	if err := e.db.QueryRow(`SELECT count(*), coalesce(max(data),'') FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&count, &data); err != nil || count != 2 || !strings.Contains(data, "instagram hello") {
		t.Fatalf("Instagram rows %d %s: %v", count, data, err)
	}
	// Removing the integration's space allowance prevents another delivery reaching the app.
	if _, err := e.db.Exec(`DELETE FROM integration_spaces WHERE integration_id = ? AND space_id = ?`, in.ID, space); err != nil {
		t.Fatal(err)
	}
	body = strings.Replace(body, "ig.one", "ig.two", 1)
	mac = hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	req := httptest.NewRequest(http.MethodPost, strings.TrimPrefix(*in.WebhookURL, hookOrigin), strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res := httptest.NewRecorder()
	e.h.ServeHTTP(res, req)
	expect(t, res, http.StatusOK)
	e.svc.drainMessages(context.Background())
	if err := e.db.QueryRow(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("disallowed space rows %d: %v", count, err)
	}

}
