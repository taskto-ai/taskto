package integrations

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestMicrosoftRegisteredSharedFiles(t *testing.T) {
	const clientID = "01234567-89ab-cdef-0123-456789abcdef"
	token := "owner-token"
	location := "https://download.example.test/file"
	downloads := 0
	transport := graphContentTransport(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, ""
		headers := make(http.Header)
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != clientID || r.Form.Get("code") != "one-time-code" || r.Form.Get("code_verifier") == "" {
				t.Error("invalid OAuth exchange")
			}
			headers.Set("Content-Type", "application/json")
			body = fmt.Sprintf(`{"access_token":%q,"refresh_token":"refresh-token","token_type":"Bearer","expires_in":3600,"scope":"openid email offline_access User.Read Files.Read.All Sites.Read.All"}`, token)
		case r.URL.Host != graphHost:
			downloads++
			if r.Header.Get("Authorization") != "" {
				t.Error("download received bearer token")
			}
			body = "hello"
		case r.URL.Path == "/v1.0/me" && (r.Header.Get("Authorization") == "Bearer owner-token" || r.Header.Get("Authorization") == "Bearer other-token"):
			body = `{"id":"subject","mail":"owner@example.test"}`
		case r.Header.Get("Authorization") != "Bearer owner-token":
			status = http.StatusNotFound
		case r.URL.Path == "/v1.0/drives/library/root/children" || strings.Contains(r.URL.Path, "/root/search("):
			body = `{"value":[{"id":"item","name":"note.txt","parentReference":{"driveId":"library"},"file":{"mimeType":"text/plain"}}]}`
			if strings.Contains(r.URL.Path, "/root/search(") && r.URL.Query().Get("$skiptoken") == "" {
				body = strings.TrimSuffix(body, "}") + `,"@odata.nextLink":"https://graph.microsoft.com/next?$skiptoken=` + strings.Repeat("a", 2048) + `"}`
			}
		case r.URL.Path == "/v1.0/drives/library/items/item":
			body = `{"id":"item","name":"note.txt","file":{"mimeType":"text/plain"}}`
		case r.URL.Path == "/v1.0/drives/library/items/item/content":
			status = http.StatusFound
			headers.Set("Location", location)
		default:
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
	})
	policy := egress.MustParse("public")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{func(c *Client) { c.http.Transport = transport }}})
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com", "member")
	body := oauthBody("microsoft")
	body["provider"] = "microsoft_files"
	body["settings"] = map[string]string{SettingClientID: clientID, microsoftDownloadHostsSetting: "download.example.test", microsoftLibrariesSetting: "library"}
	in := e.create(owner, ws, body)
	shared := e.sharedSpace(owner, ws, "Shared")
	expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("spaces/%d/members", shared)), map[string]any{"user_id": other.id, "role": "viewer"}), http.StatusNoContent)
	base := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	expect(t, owner.do(http.MethodPut, base+"/spaces", map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	start, cookie := beginDriveOAuth(t, owner, base+"/connect")
	if start.Host != "login.microsoftonline.com" || !strings.Contains(start.Query().Get("scope"), "Files.Read.All") {
		t.Fatal("unexpected Microsoft authorization")
	}
	expect(t, finishDriveOAuth(e, owner.cookie, cookie, start.Query().Get("state")), http.StatusOK)
	ctx := context.Background()
	if _, err := e.svc.TokenFor(ctx, ws, in.ID, other.id); err == nil {
		t.Fatal("other user obtained owner's token")
	}
	if _, err := e.svc.SearchFiles(ctx, ws, in.ID, other.id, "note", ""); err == nil {
		t.Fatal("unconnected user searched")
	}
	scope := graphContainerID("drive", "library")
	path := wsPath(ws, fmt.Sprintf("files/%d/items", in.ID))
	list := owner.do(http.MethodGet, path+"?folder="+scope, nil)
	expect(t, list, http.StatusOK)
	items := decode[FileList](t, list).Items
	if len(items) != 1 || items[0].ID != graphItemID("library", "item") {
		t.Fatalf("list = %+v", items)
	}
	result, err := e.svc.SearchFilesScope(ctx, ws, in.ID, owner.id, "note", scope, "")
	if err != nil || len(result.Items) != 1 || result.Items[0].ID != items[0].ID {
		t.Fatalf("scoped search = %+v, %v", result, err)
	}
	searchPath := path + "/search"
	searchQuery := url.Values{"q": {"note"}, "scope": {scope}}
	page := owner.do(http.MethodGet, searchPath+"?"+searchQuery.Encode(), nil)
	expect(t, page, http.StatusOK)
	first := decode[FileList](t, page)
	if len(first.Items) != 1 || len(first.Next) != 2092 {
		t.Fatalf("scoped HTTP first page = %+v", first)
	}
	searchQuery.Set("page", first.Next)
	page = owner.do(http.MethodGet, searchPath+"?"+searchQuery.Encode(), nil)
	expect(t, page, http.StatusOK)
	if next := decode[FileList](t, page); len(next.Items) != 1 || next.Next != "" {
		t.Fatalf("scoped HTTP continuation = %+v", next)
	}
	id := items[0].ID
	content, err := e.svc.ReadFile(ctx, ws, in.ID, owner.id, id)
	if err != nil || content != "hello" || downloads != 1 {
		t.Fatalf("read = %q, %v; downloads %d", content, err, downloads)
	}
	chat := &fakeChatSender{}
	e.svc.SetChatSender(chat)
	expect(t, owner.do(http.MethodPost, path+"/"+id+"/send", map[string]any{"conversation_id": 1}), http.StatusAccepted)
	if chat.content != fmt.Sprintf("Read the file at taskto file ref drive:%d:%s and tell me about it.", in.ID, id) {
		t.Fatalf("send = %q", chat.content)
	}
	for _, bad := range []string{"https://download.example.test.evil.test/file", "http://download.example.test/file", "https://other.example.test/file"} {
		location = bad
		if _, err := e.svc.ReadFile(ctx, ws, in.ID, owner.id, id); err == nil || downloads != 1 {
			t.Fatalf("accepted download location %q", bad)
		}
	}
	token = "other-token"
	start, cookie = beginDriveOAuth(t, other, base+"/connect")
	expect(t, finishDriveOAuth(e, other.cookie, cookie, start.Query().Get("state")), http.StatusOK)
	if _, err := e.svc.ReadFile(ctx, ws, in.ID, other.id, id); err == nil {
		t.Fatal("other connection read owner file")
	}
	expectCode(t, other.do(http.MethodGet, path+"/"+id+"/content", nil), http.StatusNotFound, "files_item_not_found")
}
