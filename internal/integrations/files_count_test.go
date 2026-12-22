package integrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/egress"
)

const (
	probeFileID      = "probeFileIdQ4plan"
	probeFileName    = "Probe Quarterly Plan.txt"
	probeFolderID    = "probeFolderIdFinance"
	probeContent     = "probe secret content of the plan"
	probeQuery       = "probe query about margins"
	probeImageID     = "probeImageIdChart"
	probeImageName   = "Probe Margin Chart.png"
	probeMissingID   = "probeMissingIdGone"
	probeProviderMsg = "probe provider detail text"
	probeNextPage    = "probeNextPageToken"
)

func probes(integration int64) map[string]string {
	return map[string]string{
		"file id":          probeFileID,
		"file name":        probeFileName,
		"folder id":        probeFolderID,
		"content":          probeContent,
		"query":            probeQuery,
		"image id":         probeImageID,
		"image name":       probeImageName,
		"missing id":       probeMissingID,
		"provider message": probeProviderMsg,
		"page token":       probeNextPage,
		"file ref":         fmt.Sprintf("drive:%d:%s", integration, probeFileID),
	}
}

func countingDrive(t *testing.T, duringRead *atomic.Pointer[func()]) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer owner-token" {
			http.Error(w, probeProviderMsg, http.StatusNotFound)
			return
		}
		media := r.URL.Query().Get("alt") == "media"
		switch {
		case r.URL.Path == "/drive/v3/files" && r.URL.Query().Get("pageToken") == "":
			fmt.Fprintf(w, `{"files":[{"id":%q,"name":%q,"mimeType":"text/plain"}],"nextPageToken":%q}`, probeFileID, probeFileName, probeNextPage)
		case r.URL.Path == "/drive/v3/files":
			fmt.Fprintf(w, `{"files":[{"id":%q,"name":%q,"mimeType":"image/png"}]}`, probeImageID, probeImageName)
		case r.URL.Path == "/drive/v3/files/"+probeFileID && media:
			if hook := duringRead.Load(); hook != nil {
				(*hook)()
			}
			fmt.Fprint(w, probeContent)
		case r.URL.Path == "/drive/v3/files/"+probeFileID:
			fmt.Fprintf(w, `{"id":%q,"name":%q,"mimeType":"text/plain"}`, probeFileID, probeFileName)
		case r.URL.Path == "/drive/v3/files/"+probeImageID && media:
			fmt.Fprint(w, "\x89PNG probe image bytes")
		case r.URL.Path == "/drive/v3/files/"+probeImageID:
			fmt.Fprintf(w, `{"id":%q,"name":%q,"mimeType":"image/png"}`, probeImageID, probeImageName)
		default:
			http.Error(w, probeProviderMsg, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type countsWorld struct {
	e               *env
	owner, other    *client
	ws, integration int64
	activity        *agentactivity.Service
	chat            *fakeChatSender
	duringRead      *atomic.Pointer[func()]
}

func newCountsWorld(t *testing.T) *countsWorld {
	t.Helper()
	duringRead := &atomic.Pointer[func()]{}
	srv := countingDrive(t, duringRead)
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))}})
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com", "member")
	integration, _ := setupDriveOAuth(t, e, owner, ws)
	shared := e.sharedSpace(owner, ws, "Shared")
	expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("spaces/%d/members", shared)), map[string]any{"user_id": other.id, "role": "viewer"}), http.StatusNoContent)
	expect(t, owner.do(http.MethodPut, wsPath(ws, fmt.Sprintf("integrations/%d/spaces", integration)), map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	w := &countsWorld{e: e, owner: owner, other: other, ws: ws, integration: integration, activity: agentactivity.New(e.db), chat: &fakeChatSender{}, duringRead: duringRead}
	e.svc.SetFileCounter(w.activity)
	e.svc.SetChatSender(w.chat)
	w.connect(owner, "owner-token")
	return w
}

func (w *countsWorld) connect(user *client, token string) {
	w.e.t.Helper()
	err := w.e.store.write(context.Background(), func(tx *sql.Tx) error {
		_, err := w.e.store.saveConnection(context.Background(), tx, w.ws, w.integration, user.id, newConnection{subject: fmt.Sprint(user.id), label: "test@example.com", scopes: []string{driveScope}, token: &oauth2.Token{AccessToken: token, Expiry: time.Now().Add(time.Hour)}})
		return err
	})
	if err != nil {
		w.e.t.Fatal(err)
	}
}

func (w *countsWorld) files(rest string) string {
	return wsPath(w.ws, fmt.Sprintf("files/%d/items%s", w.integration, rest))
}

func (w *countsWorld) raw(c *client, method, path, contentType, body string) *httptest.ResponseRecorder {
	w.e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, r)
	return rec
}

func (w *countsWorld) counts(user int64) map[string]int64 {
	w.e.t.Helper()
	return fileCountsOf(w.e.t, w.e.db, user)
}

func fileCountsOf(t *testing.T, db *sql.DB, user int64) map[string]int64 {
	t.Helper()
	rows, err := db.Query(`SELECT kind, name, count FROM agent_activity_daily WHERE user_id = ? AND kind LIKE 'file\_%' ESCAPE '\'`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var kind, name string
		var n int64
		if err := rows.Scan(&kind, &name, &n); err != nil {
			t.Fatal(err)
		}
		out[kind+":"+name] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *countsWorld) expectCounts(user int64, want map[string]int64) {
	w.e.t.Helper()
	got := w.counts(user)
	if len(got) != len(want) {
		w.e.t.Fatalf("counts = %v, want %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			w.e.t.Fatalf("counts = %v, want %v", got, want)
		}
	}
}

func (w *countsWorld) everyRowHoldsNone(secrets map[string]string) {
	t := w.e.t
	t.Helper()
	rows, err := w.e.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	_ = rows.Close()
	for _, table := range tables {
		r, err := w.e.db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			continue
		}
		cols, _ := r.Columns()
		for r.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for _, v := range values {
				text := fmt.Sprint(v)
				if b, ok := v.([]byte); ok {
					text = string(b)
				}
				for name, secret := range secrets {
					if strings.Contains(text, secret) {
						t.Errorf("the %s is in a row of %s", name, table)
					}
				}
			}
		}
		_ = r.Close()
	}
}

func TestFileReadAuditHasCountsOnly(t *testing.T) {
	w := newCountsWorld(t)
	ctx := context.Background()
	empty := map[string]any{}

	list := w.owner.do(http.MethodPost, w.files(""), map[string]any{"folder": probeFolderID})
	expect(t, list, http.StatusOK)
	expect(t, w.owner.do(http.MethodPost, w.files(""), map[string]any{"folder": probeFolderID, "page": decode[FileList](t, list).Next}), http.StatusOK)
	search := map[string]any{"q": probeQuery}
	first := w.owner.do(http.MethodPost, w.files("/search"), search)
	expect(t, first, http.StatusOK)
	expect(t, w.owner.do(http.MethodPost, w.files("/search"), map[string]any{"q": probeQuery, "page": decode[FileList](t, first).Next}), http.StatusOK)
	content := w.owner.do(http.MethodPost, w.files("/"+probeFileID+"/content"), empty)
	expect(t, content, http.StatusOK)
	if content.Body.String() != probeContent {
		t.Fatalf("content = %q", content.Body.String())
	}
	send := map[string]any{"conversation_id": 1, "request_id": "drive-send-probe"}
	expect(t, w.owner.do(http.MethodPost, w.files("/"+probeFileID+"/send"), send), http.StatusAccepted)
	expect(t, w.owner.do(http.MethodPost, w.files("/"+probeFileID+"/send"), send), http.StatusAccepted)
	if w.chat.calls != 2 {
		t.Fatalf("the retried send reached the chat %d times", w.chat.calls)
	}
	w.expectCounts(w.owner.id, map[string]int64{"file_list:google_drive": 1, "file_search:google_drive": 1, "file_read:google_drive": 1, "file_send:google_drive": 1})

	result, err := w.e.svc.SearchFiles(ctx, w.ws, w.integration, w.owner.id, probeQuery, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.svc.SearchFiles(ctx, w.ws, w.integration, w.owner.id, probeQuery, result.Next); err != nil {
		t.Fatal(err)
	}
	read, err := w.e.svc.ReadFile(ctx, w.ws, w.integration, w.owner.id, probeFileID)
	if err != nil || read != probeContent {
		t.Fatalf("read = %q, %v", read, err)
	}
	counted := map[string]int64{"file_list:google_drive": 1, "file_search:google_drive": 2, "file_read:google_drive": 2, "file_send:google_drive": 1}
	w.expectCounts(w.owner.id, counted)

	for _, route := range []string{w.files("?folder=" + probeFolderID), w.files("/search?q=probe"), w.files("/" + probeFileID + "/content")} {
		if rec := w.raw(w.owner, http.MethodGet, route, "", ""); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d, want 405", route, rec.Code)
		}
		if rec := w.raw(w.owner, http.MethodPost, strings.SplitN(route, "?", 2)[0], "text/plain", `{"q":"probe"}`); rec.Code < 400 {
			t.Fatalf("a POST to %s that isn't JSON = %d, want a refusal", route, rec.Code)
		}
	}
	if rec := w.raw(w.owner, http.MethodPost, w.files("/"+probeFileID+"/content"), "", ""); rec.Code < 400 {
		t.Fatalf("a POST with no body or type = %d", rec.Code)
	}
	w.expectCounts(w.owner.id, counted)

	w.e.svc.SetChatSender(refusingChat{})
	expectCode(t, w.owner.do(http.MethodPost, w.files("/"+probeFileID+"/send"), map[string]any{"conversation_id": 99}), http.StatusNotFound, "conversation_not_found")
	expectCode(t, w.owner.do(http.MethodPost, w.files("/"+probeMissingID+"/content"), empty), http.StatusNotFound, "files_item_not_found")
	expectCode(t, w.owner.do(http.MethodPost, w.files("/"+probeMissingID+"/send"), map[string]any{"conversation_id": 1}), http.StatusNotFound, "files_item_not_found")
	if _, err := w.e.svc.ReadFile(ctx, w.ws, w.integration, w.owner.id, probeMissingID); err == nil {
		t.Fatal("a missing file was read")
	}
	if _, err := w.e.svc.ReadFile(ctx, w.ws, w.integration, w.owner.id, probeImageID); err == nil {
		t.Fatal("an image was read as text")
	}
	if _, err := w.e.svc.SearchFiles(ctx, w.ws, w.integration, w.owner.id, "", ""); err == nil {
		t.Fatal("an empty query searched")
	}
	expectCode(t, w.other.do(http.MethodPost, w.files("/"+probeFileID+"/content"), empty), http.StatusNotFound, "files_not_connected")
	if _, err := w.e.svc.ReadFile(ctx, w.ws, w.integration, w.other.id, probeFileID); err == nil {
		t.Fatal("an unconnected member read a file")
	}
	w.connect(w.other, "other-token")
	if _, err := w.e.svc.ReadFile(ctx, w.ws, w.integration, w.other.id, probeFileID); err == nil {
		t.Fatal("another member's connection read the owner's file")
	}
	expectCode(t, w.other.do(http.MethodPost, w.files("/search"), search), http.StatusNotFound, "files_item_not_found")
	w.expectCounts(w.owner.id, counted)
	w.expectCounts(w.other.id, map[string]int64{})

	report, err := w.activity.View(ctx, w.ws, w.owner.id, time.Now().UTC().Format("2006-01-02"), time.Now().UTC().Format("2006-01-02"))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reply), `"cloud_files":[{"source":"google_drive","listed":1,"searched":2,"read":2,"sent":1}]`) {
		t.Fatalf("the admin's reply = %s", reply)
	}
	secrets := probes(w.integration)
	audittest.NoSecretsIn(t, reply, secrets)
	audittest.NoSecrets(t, w.e.db, secrets)
	audittest.NoSecretsIn(t, []byte(w.e.logs.String()), secrets)
	w.everyRowHoldsNone(secrets)
}

type refusingChat struct{}

func (refusingChat) SendOwned(w http.ResponseWriter, _ *http.Request, _ int64, _, _ string) bool {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"conversation not found","code":"conversation_not_found"}`))
	return false
}

func TestAMicrosoftFileUseIsCountedUnderItsOwnSource(t *testing.T) {
	transport := graphContentTransport(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, ""
		headers := make(http.Header)
		switch {
		case r.URL.Host != graphHost:
			body = probeContent
		case r.Header.Get("Authorization") != "Bearer owner-token":
			status = http.StatusNotFound
		case strings.Contains(r.URL.Path, "/root/search("):
			body = fmt.Sprintf(`{"value":[{"id":"item","name":%q,"parentReference":{"driveId":"library"},"file":{"mimeType":"text/plain"}}]}`, probeFileName)
		case r.URL.Path == "/v1.0/drives/library/items/item":
			body = fmt.Sprintf(`{"id":"item","name":%q,"file":{"mimeType":"text/plain"}}`, probeFileName)
		case r.URL.Path == "/v1.0/drives/library/items/item/content":
			status = http.StatusFound
			headers.Set("Location", "https://download.example.test/file")
		default:
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
	})
	policy := egress.MustParse("public")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{func(c *Client) { c.http.Transport = transport }}})
	owner, ws := e.setup()
	body := oauthBody("microsoft")
	body["provider"] = "microsoft_files"
	body["settings"] = map[string]string{SettingClientID: "01234567-89ab-cdef-0123-456789abcdef", microsoftDownloadHostsSetting: "download.example.test", microsoftLibrariesSetting: "library"}
	in := e.create(owner, ws, body)
	var private int64
	if err := e.db.QueryRow("SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?", ws, owner.id).Scan(&private); err != nil {
		t.Fatal(err)
	}
	expect(t, owner.do(http.MethodPut, wsPath(ws, fmt.Sprintf("integrations/%d/spaces", in.ID)), map[string]any{"spaces": []int64{private}}), http.StatusOK)
	w := &countsWorld{e: e, owner: owner, ws: ws, integration: in.ID, activity: agentactivity.New(e.db)}
	e.svc.SetFileCounter(w.activity)
	w.connect(owner, "owner-token")
	ctx := context.Background()
	expect(t, owner.do(http.MethodPost, w.files(""), map[string]any{"folder": "sites"}), http.StatusOK)
	if _, err := e.svc.SearchFiles(ctx, ws, in.ID, owner.id, probeQuery, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.ReadFile(ctx, ws, in.ID, owner.id, graphItemID("library", "item")); err != nil || got != probeContent {
		t.Fatalf("read = %q, %v", got, err)
	}
	w.expectCounts(owner.id, map[string]int64{"file_list:microsoft_files": 1, "file_search:microsoft_files": 1, "file_read:microsoft_files": 1})
}
