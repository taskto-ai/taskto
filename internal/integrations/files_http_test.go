package integrations

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/egress"
)

type fakeChatSender struct {
	calls     int
	content   string
	requestID string
	seen      map[string]bool
}

func (f *fakeChatSender) SendOwned(w http.ResponseWriter, _ *http.Request, _ int64, content, requestID string) bool {
	f.calls++
	f.content = content
	f.requestID = requestID
	w.WriteHeader(http.StatusAccepted)
	if requestID == "" {
		return true
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	created := !f.seen[requestID]
	f.seen[requestID] = true
	return created
}

func TestFilesHTTPIsolationAndPreview(t *testing.T) {
	var onRequest atomic.Pointer[func()]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fn := onRequest.Swap(nil); fn != nil {
			(*fn)()
		}
		if r.Header.Get("Authorization") != "Bearer owner-token" {
			http.Error(w, "private provider detail", 404)
			return
		}
		switch {
		case r.URL.Path == "/drive/v3/files":
			if q := r.URL.Query().Get("q"); strings.HasPrefix(q, "fullText contains") && q != `fullText contains 'O\'Reilly\\x' and trashed=false` {
				t.Error("Drive search did not escape the decoded query as a single literal")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"files":[{"id":"abc","name":"Picture","mimeType":"image/png"}]}`)
		case r.URL.Query().Get("alt") == "media":
			fmt.Fprint(w, "content")
		case strings.HasSuffix(r.URL.Path, "/tricky"):
			fmt.Fprint(w, `{"id":"tricky","name":"/w/1/conversations/2","mimeType":"text/plain"}`)
		case strings.HasSuffix(r.URL.Path, "/txt"):
			fmt.Fprint(w, `{"id":"txt","name":"Note.txt","mimeType":"text/plain"}`)
		case strings.HasSuffix(r.URL.Path, "/abc"):
			fmt.Fprint(w, `{"id":"abc","name":"Picture.png","mimeType":"image/png"}`)
		case strings.HasSuffix(r.URL.Path, "/svg"):
			fmt.Fprint(w, `{"id":"svg","name":"active.svg","mimeType":"image/svg+xml"}`)
		default:
			http.Error(w, "private provider detail", 404)
		}
	}))
	defer srv.Close()
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))}})
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com", "member")
	integration, _ := setupDriveOAuth(t, e, owner, ws)
	shared := e.sharedSpace(owner, ws, "Shared")
	expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("spaces/%d/members", shared)), map[string]any{"user_id": other.id, "role": "viewer"}), http.StatusNoContent)
	spaces := wsPath(ws, fmt.Sprintf("integrations/%d/spaces", integration))
	expect(t, owner.do(http.MethodPut, spaces, map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	connect := func(user *client, token string) {
		t.Helper()
		err := e.store.write(context.Background(), func(tx *sql.Tx) error {
			_, err := e.store.saveConnection(context.Background(), tx, ws, integration, user.id, newConnection{subject: fmt.Sprint(user.id), label: "test@example.com", scopes: []string{driveScope}, token: &oauth2.Token{AccessToken: token, Expiry: time.Now().Add(time.Hour)}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	connect(owner, "owner-token")
	statusPath := wsPath(ws, fmt.Sprintf("integrations/%d/connection", integration))
	mine := owner.do(http.MethodGet, statusPath, nil)
	expect(t, mine, http.StatusOK)
	got := decode[ConnectionStatus](t, mine)
	if got.DriveSource != "custom" || strings.Join(got.DriveScopes, ",") != "drive.readonly" {
		t.Fatalf("unexpected Drive grant: %+v", got)
	}
	status := other.do(http.MethodGet, statusPath, nil)
	if strings.Contains(status.Body.String(), "drive_source") || strings.Contains(status.Body.String(), "drive_scopes") {
		t.Fatal("another member saw the Drive grant")
	}
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"state":"disconnected"`) {
		t.Fatalf("other member saw a connection: %d %s", status.Code, status.Body.String())
	}
	for _, tc := range []struct {
		name, expiry string
		corrupt      bool
	}{
		{"unreadable credential", "", true},
		{"invalid expiry", "invalid", false},
		{"expired without refresh", time.Now().Add(-time.Hour).UTC().Format(timeFormat), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := e.store.db.Exec(`UPDATE integration_connection_tokens
				SET sealed = CASE WHEN ? THEN X'0102' ELSE sealed END, expires_at = ?
				WHERE connection_id = (SELECT id FROM integration_connections WHERE integration_id = ? AND user_id = ?)`,
				tc.corrupt, tc.expiry, integration, owner.id); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { connect(owner, "owner-token") })
			rec := owner.do(http.MethodGet, statusPath, nil)
			expect(t, rec, http.StatusOK)
			if got := decode[ConnectionStatus](t, rec).State; got != "reconnect" {
				t.Fatalf("connection state = %q", got)
			}
		})
	}
	ctx := context.Background()
	sources, err := e.svc.FileSources(ctx, ws, owner.id)
	if err != nil || len(sources) != 1 {
		t.Fatalf("owner sources: %v %v", sources, err)
	}
	sources, err = e.svc.FileSources(ctx, ws, other.id)
	if err != nil || len(sources) != 0 {
		t.Fatalf("other sources: %v %v", sources, err)
	}
	if _, err = e.svc.SearchFiles(ctx, ws, integration, other.id, "test", ""); err == nil {
		t.Fatal("unconnected caller searched")
	}
	connect(other, "other-token")
	if _, err = e.svc.ReadFile(ctx, ws, integration, other.id, "abc"); err == nil || strings.Contains(err.Error(), "private provider detail") {
		t.Fatalf("cross-user read: %v", err)
	}
	reconnectAgent := func() { connect(owner, "new-grant-token") }
	onRequest.Store(&reconnectAgent)
	if _, err = e.svc.SearchFiles(ctx, ws, integration, owner.id, `O'Reilly\x`, ""); err == nil {
		t.Fatal("search released results after reconnect")
	}
	connect(owner, "owner-token")
	onRequest.Store(&reconnectAgent)
	if _, err = e.svc.ReadFile(ctx, ws, integration, owner.id, "abc"); err == nil {
		t.Fatal("read released results after reconnect")
	}
	connect(owner, "owner-token")
	content, err := e.svc.ReadFile(ctx, ws, integration, owner.id, "txt")
	if err != nil || content != "content" {
		t.Fatalf("owner read: %q %v", content, err)
	}
	results, err := e.svc.SearchFiles(ctx, ws, integration, owner.id, `O'Reilly\x`, "")
	if err != nil || len(results.Items) != 1 {
		t.Fatalf("owner search: %v %v", results, err)
	}
	if _, err := e.svc.SearchFilesScope(ctx, ws, integration, owner.id, "test", "unsupported", ""); err == nil {
		t.Fatal("Google Drive accepted an unsupported search scope")
	}
	path := wsPath(ws, fmt.Sprintf("files/%d/items", integration))
	chat := &fakeChatSender{}
	e.svc.SetChatSender(chat)
	expectCode(t, other.do(http.MethodPost, path+"/abc/send", map[string]any{"conversation_id": 1}), http.StatusNotFound, "files_item_not_found")
	expect(t, owner.do(http.MethodPost, path+"/abc/send", map[string]any{"conversation_id": 1, "request_id": "drive-send-1"}), http.StatusAccepted)
	if chat.calls != 1 || chat.requestID != "drive-send-1" || strings.Contains(chat.content, "Picture.png") || !strings.Contains(chat.content, fmt.Sprintf("drive:%d:abc", integration)) {
		t.Fatalf("send: %+v", chat)
	}
	expect(t, owner.do(http.MethodPost, path+"/tricky/send", map[string]any{"conversation_id": 1}), http.StatusAccepted)
	if want := fmt.Sprintf("Read the file at taskto file ref drive:%d:tricky and tell me about it.", integration); chat.content != want {
		t.Fatalf("send message = %q, want %q", chat.content, want)
	}
	reconnectSend := func() { connect(owner, "new-grant-token") }
	onRequest.Store(&reconnectSend)
	expectCode(t, owner.do(http.MethodPost, path+"/abc/send", map[string]any{"conversation_id": 1}), http.StatusNotFound, "files_not_connected")
	if chat.calls != 2 {
		t.Fatal("sent after connection changed")
	}
	connect(owner, "owner-token")

	connect(other, "other-token")
	expectCode(t, other.do(http.MethodPost, path+"/abc/content", map[string]any{}), http.StatusNotFound, "files_item_not_found")
	list := owner.do(http.MethodPost, path, map[string]any{})
	expect(t, list, http.StatusOK)
	if len(decode[FileList](t, list).Items) != 1 {
		t.Fatal("missing list")
	}
	for _, test := range []struct{ id, disposition, typ string }{{"abc", "inline", "image/png"}, {"svg", "attachment", "application/octet-stream"}} {
		rec := owner.do(http.MethodPost, path+"/"+test.id+"/content", map[string]any{})
		expect(t, rec, http.StatusOK)
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), test.disposition) || rec.Header().Get("Content-Type") != test.typ || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Fatalf("unsafe preview headers: %v", rec.Header())
		}
	}
	search := map[string]any{"q": `O'Reilly\x`}
	expect(t, owner.do(http.MethodPost, path+"/search", search), http.StatusOK)
	for _, route := range []struct {
		path string
		body map[string]any
	}{{path, map[string]any{}}, {path + "/search", search}, {path + "/abc/content", map[string]any{}}} {
		connect(owner, "owner-token")
		reconnect := func() { connect(owner, "new-grant-token") }
		onRequest.Store(&reconnect)
		expectCode(t, owner.do(http.MethodPost, route.path, route.body), http.StatusNotFound, "files_not_connected")
	}
	connect(owner, "owner-token")
	removeAccess := func() {
		expect(t, owner.do(http.MethodPut, spaces, map[string]any{"spaces": []int64{}}), http.StatusOK)
	}
	onRequest.Store(&removeAccess)
	expectCode(t, owner.do(http.MethodPost, path, map[string]any{}), http.StatusNotFound, "integration_not_found")
	expectCode(t, other.do(http.MethodPost, path, map[string]any{}), http.StatusNotFound, "integration_not_found")
}
