package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/egress"
)

const (
	cloudContent        = "cloud-body-zebra-quartz-7719: the quarterly plan nobody else may read"
	cloudName           = "plan-zebra-name.txt"
	cloudProviderDetail = "provider-private-detail-4411"
	cloudDriveID        = "drive1"
	cloudGraphItem      = "item1"
)

var cloudFull = cloudContent + "\n" + strings.Repeat("filler line of the file\n", 40)

type cloudMode string

const (
	cloudOK                  cloudMode = "ok"
	cloudGone                cloudMode = "gone"
	cloudForbidden           cloudMode = "forbidden"
	cloudRateLimited         cloudMode = "rate_limited"
	cloudBytesLimited        cloudMode = "bytes_rate_limited"
	cloudDriveQuota          cloudMode = "drive_quota"
	cloudUnavailable         cloudMode = "unavailable"
	cloudUnauthorized        cloudMode = "unauthorized"
	cloudUnauthorizedContent cloudMode = "unauthorized_content"
	cloudDownloadRefused     cloudMode = "download_unauthorized"
	cloudTruncated           cloudMode = "truncated"
	cloudAborted             cloudMode = "aborted"
	cloudCutJSON             cloudMode = "cut_json"
)

type cloudFake struct {
	t         *testing.T
	srv       *httptest.Server
	mu        sync.Mutex
	mode      cloudMode
	token     string
	apiCalls  int
	refreshes int
	grants    bool
	before    func()
	onRefresh func()
	each      func()
}

func newCloudFake(t *testing.T) *cloudFake {
	t.Helper()
	f := &cloudFake{t: t, mode: cloudOK}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *cloudFake) endAccessToken(grants bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token, f.grants = "", grants
}

func (f *cloudFake) hooks(before, onRefresh func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before, f.onRefresh = before, onRefresh
}

func (f *cloudFake) set(mode cloudMode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode = mode
}

func (f *cloudFake) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apiCalls
}

func (f *cloudFake) refreshCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func (f *cloudFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	if strings.HasSuffix(r.URL.Path, "/token") {
		f.refreshes++
		grants, onRefresh := f.grants, f.onRefresh
		f.onRefresh = nil
		renewed := fmt.Sprintf("owner-renewed-%d-%s", f.refreshes, strings.Repeat("n", 12))
		if grants {
			f.token = renewed
		}
		f.mu.Unlock()
		if onRefresh != nil {
			onRefresh()
		}
		w.Header().Set("Content-Type", "application/json")
		if grants {
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"owner-refresh-renewed-%s","token_type":"Bearer","expires_in":3600}`, renewed, strings.Repeat("r", 12))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":"invalid_grant","error_description":"Token has been expired or revoked. %s"}`, cloudProviderDetail)
		return
	}
	f.apiCalls++
	mode, token, before, each := f.mode, f.token, f.before, f.each
	f.before = nil
	f.mu.Unlock()
	if before != nil {
		before()
	}
	if each != nil {
		each()
	}
	download := strings.HasPrefix(r.URL.Path, "/dl/")
	contentRequest := r.URL.Query().Get("alt") == "media" || strings.HasSuffix(r.URL.Path, "/content")
	switch {
	case !download && r.Header.Get("Authorization") != "Bearer "+token,
		mode == cloudUnauthorized && !download, mode == cloudUnauthorizedContent && contentRequest, mode == cloudDownloadRefused && download:
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, `{"error":{"code":401,"message":"Invalid Credentials `+cloudProviderDetail+`"}}`, http.StatusUnauthorized)
		return
	case mode == cloudForbidden && !download:
		http.Error(w, `{"error":{"code":403,"message":"The user does not have sufficient permissions for this file. `+cloudProviderDetail+`"}}`, http.StatusForbidden)
		return
	case mode == cloudDriveQuota:
		http.Error(w, `{"error":{"code":403,"errors":[{"reason":"userRateLimitExceeded"}],"message":"`+cloudProviderDetail+`"}}`, http.StatusForbidden)
		return
	case mode == cloudBytesLimited && (download || r.URL.Query().Get("alt") == "media"), mode == cloudRateLimited:
		w.Header().Set("Retry-After", "30")
		http.Error(w, `{"error":{"code":429,"message":"Too many requests `+cloudProviderDetail+`"}}`, http.StatusTooManyRequests)
		return
	case mode == cloudUnavailable:
		http.Error(w, cloudProviderDetail, http.StatusServiceUnavailable)
		return
	case mode == cloudGone && !download:
		if r.URL.Path == "/drive/v3/files" || strings.HasSuffix(r.URL.Path, "/children") || strings.Contains(r.URL.Path, "/search(") {
			if strings.HasPrefix(r.URL.Path, "/drive/") {
				fmt.Fprint(w, `{"files":[]}`)
			} else {
				fmt.Fprint(w, `{"value":[]}`)
			}
			return
		}
		http.Error(w, `{"error":{"code":404,"message":"File not found: `+cloudProviderDetail+`"}}`, http.StatusNotFound)
		return
	}
	size := strconv.Itoa(len(cloudFull))
	switch {
	case r.URL.Path == "/drive/v3/files":
		f.body(w, mode, `{"files":[{"id":"doc1","name":"`+cloudName+`","mimeType":"text/plain","size":"`+size+`"}]}`)
	case r.URL.Path == "/drive/v3/files/doc1" && contentRequest:
		f.body(w, mode, cloudFull)
	case r.URL.Path == "/drive/v3/files/doc1":
		fmt.Fprint(w, `{"id":"doc1","name":"`+cloudName+`","mimeType":"text/plain","size":"`+size+`"}`)
	case r.URL.Path == "/v1.0/me/drive/root/children" || r.URL.Path == "/v1.0/me/drive/root/search(q='plan')":
		f.body(w, mode, `{"value":[{"id":"`+cloudGraphItem+`","name":"`+cloudName+`","size":`+size+`,"parentReference":{"driveId":"`+cloudDriveID+`"},"file":{"mimeType":"text/plain"}}]}`)
	case r.URL.Path == "/v1.0/drives/"+cloudDriveID+"/items/"+cloudGraphItem+"/content":
		w.Header().Set("Location", "https://download.example.test/dl/"+cloudGraphItem+"?signature="+cloudProviderDetail)
		w.WriteHeader(http.StatusFound)
	case r.URL.Path == "/v1.0/drives/"+cloudDriveID+"/items/"+cloudGraphItem:
		fmt.Fprint(w, `{"id":"`+cloudGraphItem+`","name":"`+cloudName+`","size":`+size+`,"parentReference":{"driveId":"`+cloudDriveID+`"},"file":{"mimeType":"text/plain"}}`)
	case r.URL.Path == "/dl/"+cloudGraphItem:
		f.body(w, mode, cloudFull)
	default:
		http.Error(w, cloudProviderDetail, http.StatusNotFound)
	}
}

func (f *cloudFake) body(w http.ResponseWriter, mode cloudMode, whole string) {
	half := whole[:len(whole)/2]
	switch mode {
	case cloudTruncated:
		w.Header().Set("Content-Length", strconv.Itoa(len(whole)))
		_, _ = w.Write([]byte(half))
	case cloudAborted:
		_, _ = w.Write([]byte(half))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	case cloudCutJSON:
		if strings.HasPrefix(whole, "{") {
			whole = strings.TrimSuffix(strings.TrimSuffix(whole, "}"), "]")
		}
		_, _ = w.Write([]byte(whole))
	default:
		_, _ = w.Write([]byte(whole))
	}
}

type cloudProvider struct {
	name   string
	body   func() map[string]any
	item   string
	folder string
}

func cloudProviders() []cloudProvider {
	return []cloudProvider{
		{
			name: "google_drive",
			body: func() map[string]any {
				body := oauthBody("drive")
				body["provider"] = "google_drive"
				body["settings"] = map[string]string{SettingClientID: googleTestClientID, "hosted_domain": "example.com"}
				return body
			},
			item: "doc1",
		},
		{
			name: "microsoft_files",
			body: func() map[string]any {
				body := oauthBody("microsoft")
				body["provider"] = "microsoft_files"
				body["settings"] = map[string]string{SettingClientID: "01234567-89ab-cdef-0123-456789abcdef", microsoftDownloadHostsSetting: "download.example.test", microsoftLibrariesSetting: cloudDriveID}
				return body
			},
			item:   graphItemID(cloudDriveID, cloudGraphItem),
			folder: "my-files",
		},
	}
}

type cloudWorld struct {
	t           *testing.T
	e           *env
	fake        *cloudFake
	owner       *client
	other       *client
	ws          int64
	integration int64
	provider    cloudProvider
	tokens      int
}

func newCloudWorld(t *testing.T, provider cloudProvider) *cloudWorld {
	t.Helper()
	fake := newCloudFake(t)
	policy := egress.MustParse("public")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{func(c *Client) { c.http.Transport = reroute{target: fake.srv.URL} }}})
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com", "member")
	in := e.create(owner, ws, provider.body())
	shared := e.sharedSpace(owner, ws, "Shared")
	expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("spaces/%d/members", shared)), map[string]any{"user_id": other.id, "role": "viewer"}), http.StatusNoContent)
	expect(t, owner.do(http.MethodPut, wsPath(ws, fmt.Sprintf("integrations/%d/spaces", in.ID)), map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	w := &cloudWorld{t: t, e: e, fake: fake, owner: owner, other: other, ws: ws, integration: in.ID, provider: provider}
	e.svc.SetFileCounter(agentactivity.New(e.db))
	w.connect(time.Now().Add(time.Hour))
	return w
}

func (w *cloudWorld) connect(expiry time.Time) int64 {
	w.t.Helper()
	w.tokens++
	token := fmt.Sprintf("owner-access-%d-%s", w.tokens, strings.Repeat("t", 12))
	var id int64
	err := w.e.store.write(context.Background(), func(tx *sql.Tx) (err error) {
		id, err = w.e.store.saveConnection(context.Background(), tx, w.ws, w.integration, w.owner.id, newConnection{
			subject: "owner-subject", label: "owner@example.com", scopes: Lookup(w.provider.name).(consentProvider).scopes(),
			token: &oauth2.Token{AccessToken: token, RefreshToken: "owner-refresh-" + strings.Repeat("r", 12), TokenType: "Bearer", Expiry: expiry}})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	w.fake.mu.Lock()
	w.fake.token = token
	w.fake.mu.Unlock()
	return id
}

func (w *cloudWorld) counts() map[string]int64 {
	w.t.Helper()
	return fileCountsOf(w.t, w.e.db, w.owner.id)
}

func (w *cloudWorld) countsGrew(label string, before map[string]int64, by map[string]int64) {
	w.t.Helper()
	after := w.counts()
	for _, use := range []string{"file_list", "file_search", "file_read", "file_send"} {
		key := use + ":" + w.provider.name
		if after[key]-before[key] != by[use] {
			w.t.Fatalf("%s: %s grew by %d, want %d", label, key, after[key]-before[key], by[use])
		}
	}
}

func (w *cloudWorld) state() string {
	w.t.Helper()
	var s string
	if err := w.e.db.QueryRow(`SELECT state FROM integration_connections WHERE integration_id = ? AND user_id = ?`, w.integration, w.owner.id).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *cloudWorld) items() string {
	return wsPath(w.ws, fmt.Sprintf("files/%d/items", w.integration))
}

func (w *cloudWorld) route(action string) *httptest.ResponseRecorder {
	w.t.Helper()
	switch action {
	case "list":
		return w.owner.do(http.MethodPost, w.items(), map[string]any{"folder": w.provider.folder})
	case "search":
		return w.owner.do(http.MethodPost, w.items()+"/search", map[string]any{"q": "plan"})
	case "content":
		return w.owner.do(http.MethodPost, w.items()+"/"+url.PathEscape(w.provider.item)+"/content", map[string]any{})
	case "send":
		return w.owner.do(http.MethodPost, w.items()+"/"+url.PathEscape(w.provider.item)+"/send", map[string]any{"conversation_id": 1})
	}
	w.t.Fatalf("unknown route %s", action)
	return nil
}

func (w *cloudWorld) tool(action string) (string, error) {
	ctx := context.Background()
	switch action {
	case "read_file":
		return w.e.svc.ReadFile(ctx, w.ws, w.integration, w.owner.id, w.provider.item)
	case "search_files":
		list, err := w.e.svc.SearchFiles(ctx, w.ws, w.integration, w.owner.id, "plan", "")
		if err != nil {
			return "", err
		}
		names := make([]string, 0, len(list.Items))
		for _, item := range list.Items {
			names = append(names, item.Name)
		}
		return strings.Join(names, ","), nil
	}
	w.t.Fatalf("unknown tool %s", action)
	return "", nil
}

func (w *cloudWorld) status() string {
	w.t.Helper()
	rec := w.owner.do(http.MethodGet, wsPath(w.ws, fmt.Sprintf("integrations/%d/connection", w.integration)), nil)
	expect(w.t, rec, http.StatusOK)
	return decode[ConnectionStatus](w.t, rec).State
}

func noCloudText(t *testing.T, label, text string) {
	t.Helper()
	for _, needle := range []string{cloudContent, cloudFull[:len(cloudFull)/2], cloudProviderDetail} {
		if strings.Contains(text, needle) {
			t.Errorf("%s holds the file's text or the provider's detail: %q", label, text)
			return
		}
	}
}

func refused(t *testing.T, label string, rec *httptest.ResponseRecorder, status int, code apierr.Code) {
	t.Helper()
	expectCodeNonFatal(t, rec, status, string(code), label)
	noCloudText(t, label, rec.Body.String())
	if strings.Contains(rec.Body.String(), cloudName) {
		t.Errorf("%s listed the file: %s", label, rec.Body.String())
	}
}

func refusedTool(t *testing.T, label, got string, err error, code apierr.Code) {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Errorf("%s = %q, %v; want code %s", label, got, err, code)
	}
	if got != "" {
		t.Errorf("%s returned %q with its refusal", label, got)
	}
	if err != nil {
		noCloudText(t, label, fmt.Sprintf("%v %+v %#v", err, err, err))
	}
}

func (w *cloudWorld) readsWhole() {
	w.t.Helper()
	rec := w.route("content")
	expect(w.t, rec, http.StatusOK)
	if rec.Body.String() != cloudFull {
		w.t.Fatalf("the content route served %d bytes, want the whole file", rec.Body.Len())
	}
	got, err := w.tool("read_file")
	if err != nil || got != cloudFull {
		w.t.Fatalf("read_file = %d bytes, %v", len(got), err)
	}
	for _, action := range []string{"list", "search"} {
		rec := w.route(action)
		expect(w.t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), cloudName) {
			w.t.Fatalf("%s lost the file: %s", action, rec.Body.String())
		}
	}
	if got, err := w.tool("search_files"); err != nil || got != cloudName {
		w.t.Fatalf("search_files = %q, %v", got, err)
	}
}

func TestUnsharedFileIsRefusedNextRead(t *testing.T) {
	for _, provider := range cloudProviders() {
		t.Run(provider.name, func(t *testing.T) {
			w := newCloudWorld(t, provider)
			chat := &fakeChatSender{}
			w.e.svc.SetChatSender(chat)
			w.readsWhole()

			w.fake.set(cloudGone)
			before := w.fake.calls()
			refused(t, "content after a delete", w.route("content"), http.StatusNotFound, apierr.CodeFilesItemNotFound)
			refused(t, "send after a delete", w.route("send"), http.StatusNotFound, apierr.CodeFilesItemNotFound)
			got, err := w.tool("read_file")
			refusedTool(t, "read_file after a delete", got, err, apierr.CodeFilesItemNotFound)
			if w.fake.calls() == before {
				t.Fatal("a read after the delete never asked the provider")
			}
			if chat.calls != 0 {
				t.Fatal("a file the provider no longer gives was sent to the chat")
			}
			for _, action := range []string{"list", "search"} {
				rec := w.route(action)
				expect(t, rec, http.StatusOK)
				if strings.Contains(rec.Body.String(), cloudName) {
					t.Fatalf("%s still listed the deleted file", action)
				}
			}
			if got, err := w.tool("search_files"); err != nil || got != "" {
				t.Fatalf("search_files after a delete = %q, %v", got, err)
			}

			w.fake.set(cloudForbidden)
			refused(t, "content after an unshare", w.route("content"), http.StatusBadGateway, apierr.CodeIntegrationProviderRefused)
			refused(t, "send after an unshare", w.route("send"), http.StatusBadGateway, apierr.CodeIntegrationProviderRefused)
			got, err = w.tool("read_file")
			refusedTool(t, "read_file after an unshare", got, err, apierr.CodeIntegrationProviderRefused)
			if chat.calls != 0 {
				t.Fatal("a file the provider refused was sent to the chat")
			}

			if w.state() != connectionActive || w.status() != "connected" {
				t.Fatalf("a file's refusal ended the person's connection: %s", w.state())
			}
			w.fake.set(cloudOK)
			w.readsWhole()
		})
	}
}

func TestRevokedGrantEndsRetrieval(t *testing.T) {
	for _, provider := range cloudProviders() {
		calls := []struct {
			name  string
			mode  cloudMode
			route string
			tool  string
		}{
			{name: "the content route", mode: cloudUnauthorized, route: "content"},
			{name: "the content route at the file's bytes", mode: cloudUnauthorizedContent, route: "content"},
			{name: "the list route", mode: cloudUnauthorized, route: "list"},
			{name: "the search route", mode: cloudUnauthorized, route: "search"},
			{name: "the send route", mode: cloudUnauthorized, route: "send"},
			{name: "read_file", mode: cloudUnauthorized, tool: "read_file"},
			{name: "read_file at the file's bytes", mode: cloudUnauthorizedContent, tool: "read_file"},
			{name: "search_files", mode: cloudUnauthorized, tool: "search_files"},
		}
		for _, call := range calls {
			for _, renewal := range []string{"its refresh is refused", "it is refused again after a refresh"} {
				t.Run(provider.name+"/the provider refuses the token at "+call.name+" and "+renewal, func(t *testing.T) {
					w := newCloudWorld(t, provider)
					w.e.svc.SetChatSender(&fakeChatSender{})
					w.readsWhole()
					w.fake.mu.Lock()
					w.fake.grants = renewal != "its refresh is refused"
					w.fake.mu.Unlock()
					w.fake.set(call.mode)
					before := w.counts()
					if call.route != "" {
						refused(t, call.route, w.route(call.route), http.StatusConflict, apierr.CodeIntegrationConnectionExpired)
					} else {
						got, err := w.tool(call.tool)
						refusedTool(t, call.tool, got, err, apierr.CodeIntegrationConnectionExpired)
					}
					w.countsGrew("a call refused after its refresh", before, nil)
					if w.fake.refreshCalls() != 1 {
						t.Fatalf("%d refreshes for one refused token, want 1", w.fake.refreshCalls())
					}
					w.revoked()
					if w.fake.refreshCalls() != 1 {
						t.Fatalf("an ended connection was refreshed again: %d refreshes", w.fake.refreshCalls())
					}
				})
			}
		}
		t.Run(provider.name+"/a request renews its token once", func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.readsWhole()
			w.fake.endAccessToken(true)
			w.fake.set(cloudUnauthorizedContent)
			before := w.counts()
			got, err := w.tool("read_file")
			refusedTool(t, "read_file renewed at its metadata and refused at the file's bytes", got, err, apierr.CodeIntegrationConnectionExpired)
			w.countsGrew("a read renewed and then refused", before, nil)
			if w.fake.refreshCalls() != 1 {
				t.Fatalf("%d refreshes in one request, want 1", w.fake.refreshCalls())
			}
			w.revoked()
		})
		t.Run(provider.name+"/the provider refuses the refresh", func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.e.svc.SetChatSender(&fakeChatSender{})
			w.readsWhole()
			w.connect(time.Now().Add(-time.Minute))
			before := w.fake.calls()
			refused(t, "content with a refused refresh", w.route("content"), http.StatusConflict, apierr.CodeIntegrationConnectionExpired)
			if w.fake.refreshCalls() != 1 || w.fake.calls() != before {
				t.Fatalf("%d refreshes and %d file requests for a refused refresh", w.fake.refreshCalls(), w.fake.calls()-before)
			}
			w.revoked()
			if w.fake.refreshCalls() != 1 {
				t.Fatalf("a refused refresh was asked again %d times", w.fake.refreshCalls()-1)
			}
		})
	}
}

var cloudCalls = []string{"content", "list", "search", "send", "read_file", "search_files"}

func (w *cloudWorld) do(action string) (string, error) {
	w.t.Helper()
	if action == "read_file" || action == "search_files" {
		return w.tool(action)
	}
	rec := w.route(action)
	return rec.Body.String(), routeErr(w.t, rec)
}

func TestAnAccessTokenTheProviderRefusesIsRenewedOnceAndTheReadGoesOn(t *testing.T) {
	for _, provider := range cloudProviders() {
		t.Run(provider.name, func(t *testing.T) {
			w := newCloudWorld(t, provider)
			chat := &fakeChatSender{}
			w.e.svc.SetChatSender(chat)
			w.readsWhole()
			renewed := w.counts()
			for _, action := range cloudCalls {
				refreshes := w.fake.refreshCalls()
				w.fake.endAccessToken(true)
				got, err := w.do(action)
				if err != nil {
					t.Fatalf("%s after a renewal: %v", action, err)
				}
				if want := map[string]string{"content": cloudFull, "read_file": cloudFull, "search_files": cloudName}[action]; want != "" && got != want {
					t.Fatalf("%s after a renewal served %d bytes", action, len(got))
				}
				if w.fake.refreshCalls() != refreshes+1 {
					t.Fatalf("%s: %d refreshes for one refused token", action, w.fake.refreshCalls()-refreshes)
				}
				if w.state() != connectionActive || w.status() != "connected" {
					t.Fatalf("%s: a token a refresh could renew ended the connection: %s", action, w.state())
				}
			}
			if chat.calls != 1 {
				t.Fatalf("the send after a renewal reached the chat %d times", chat.calls)
			}
			w.countsGrew("calls retried once after a renewal", renewed, map[string]int64{"file_read": 2, "file_list": 1, "file_search": 2, "file_send": 1})
			w.readsWhole()
		})
		t.Run(provider.name+"/at the same time", func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.readsWhole()
			before := w.counts()
			w.fake.endAccessToken(true)
			const readers = 8
			var arrived atomic.Int32
			together := make(chan struct{})
			w.fake.mu.Lock()
			w.fake.each = func() {
				if arrived.Add(1) == readers {
					close(together)
				}
				select {
				case <-together:
				case <-time.After(10 * time.Second):
				}
			}
			w.fake.mu.Unlock()
			errs := make(chan error, readers)
			for range readers {
				go func() {
					got, err := w.tool("read_file")
					if err == nil && got != cloudFull {
						err = fmt.Errorf("read %d bytes", len(got))
					}
					errs <- err
				}()
			}
			for range readers {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
			if arrived.Load() < readers {
				t.Fatalf("only %d reads reached the provider", arrived.Load())
			}
			if w.fake.refreshCalls() != 1 {
				t.Fatalf("%d refreshes for %d reads refused at once, want 1", w.fake.refreshCalls(), readers)
			}
			w.countsGrew("reads renewed together", before, map[string]int64{"file_read": readers})
			if w.state() != connectionActive {
				t.Fatalf("state %s", w.state())
			}
		})
	}
}

func TestARefusedTokenEndsOnlyTheConnectionItCameFrom(t *testing.T) {
	for _, provider := range cloudProviders() {
		t.Run(provider.name+"/a reconnect while the token is refused", func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.e.svc.SetChatSender(&fakeChatSender{})
			w.readsWhole()
			for _, action := range cloudCalls {
				w.fake.set(cloudUnauthorized)
				w.fake.hooks(func() { w.connect(time.Now().Add(time.Hour)); w.fake.set(cloudOK) }, nil)
				if _, err := w.do(action); err != nil {
					t.Fatalf("%s after a reconnect during the call: %v", action, err)
				}
				if w.fake.refreshCalls() != 0 || w.state() != connectionActive {
					t.Fatalf("%s: %d refreshes, state %s, for a token a reconnect replaced", action, w.fake.refreshCalls(), w.state())
				}
			}
		})
		for _, race := range []string{"during the refused refresh", "after the refresh, while its token is refused"} {
			t.Run(provider.name+"/a reconnect "+race, func(t *testing.T) {
				w := newCloudWorld(t, provider)
				w.e.svc.SetChatSender(&fakeChatSender{})
				w.readsWhole()
				for _, action := range cloudCalls {
					w.fake.set(cloudUnauthorized)
					reconnect := func() { w.connect(time.Now().Add(time.Hour)) }
					if race == "during the refused refresh" {
						w.fake.hooks(nil, reconnect)
					} else {
						w.fake.mu.Lock()
						w.fake.grants = true
						w.fake.mu.Unlock()
						w.fake.hooks(nil, func() { w.fake.hooks(reconnect, nil) })
					}
					got, err := w.do(action)
					var ae *apierr.Error
					if !errors.As(err, &ae) || ae.Code != apierr.CodeFilesNotConnected {
						t.Fatalf("%s: a refusal of the token a reconnect replaced = %v", action, err)
					}
					noCloudText(t, "a refusal of a replaced token", got)
					if w.state() != connectionActive || w.status() != "connected" {
						t.Fatalf("%s: a refusal of the old token ended the new connection: %s", action, w.state())
					}
					w.fake.set(cloudOK)
					w.readsWhole()
				}
			})
		}
	}
}

func TestASignedDownloadLinkThatRefusesKeepsTheConnection(t *testing.T) {
	provider := cloudProviders()[1]
	w := newCloudWorld(t, provider)
	w.readsWhole()
	w.fake.mu.Lock()
	w.fake.grants = true
	w.fake.mu.Unlock()
	w.fake.set(cloudDownloadRefused)
	refused(t, "content with a refused download link", w.route("content"), http.StatusBadGateway, apierr.CodeIntegrationProviderRefused)
	got, err := w.tool("read_file")
	refusedTool(t, "read_file with a refused download link", got, err, apierr.CodeIntegrationProviderRefused)
	if w.fake.refreshCalls() != 0 || w.state() != connectionActive || w.status() != "connected" {
		t.Fatalf("a download link's 401 was taken for the person's token: %d refreshes, state %s", w.fake.refreshCalls(), w.state())
	}
	w.fake.set(cloudOK)
	w.readsWhole()
}

func routeErr(t *testing.T, rec *httptest.ResponseRecorder) error {
	t.Helper()
	if rec.Code == http.StatusOK || rec.Code == http.StatusAccepted {
		return nil
	}
	body := decode[struct {
		Code string `json:"code"`
	}](t, rec)
	return apierr.New(rec.Code, apierr.Code(body.Code), "refused")
}

func (w *cloudWorld) revoked() {
	w.t.Helper()
	if w.state() != connectionRefreshFailed || w.status() != "reconnect" {
		w.t.Fatalf("connection state %s, status %s after the provider refused the grant", w.state(), w.status())
	}
	w.fake.set(cloudOK)
	before := w.fake.calls()
	for _, action := range []string{"content", "list", "search", "send"} {
		refused(w.t, action+" after the grant was refused", w.route(action), http.StatusConflict, apierr.CodeIntegrationConnectionExpired)
	}
	for _, tool := range []string{"read_file", "search_files"} {
		got, err := w.tool(tool)
		refusedTool(w.t, tool+" after the grant was refused", got, err, apierr.CodeIntegrationConnectionExpired)
	}
	if sources, err := w.e.svc.FileSources(context.Background(), w.ws, w.owner.id); err != nil || len(sources) != 0 {
		w.t.Fatalf("a refused grant is still a file source: %v %v", sources, err)
	}
	if w.fake.calls() != before {
		w.t.Fatalf("%d file requests went to the provider with a refused grant", w.fake.calls()-before)
	}
	w.connect(time.Now().Add(time.Hour))
	w.readsWhole()
}

func TestRateLimitedOrPartialReadServesNothing(t *testing.T) {
	for _, provider := range cloudProviders() {
		t.Run(provider.name, func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.e.svc.SetChatSender(&fakeChatSender{})
			for _, mode := range []cloudMode{cloudRateLimited, cloudBytesLimited, cloudDriveQuota, cloudUnavailable, cloudTruncated, cloudAborted, cloudCutJSON} {
				w.readsWhole()
				w.fake.set(mode)
				actions := []string{"content"}
				if mode != cloudBytesLimited {
					actions = append(actions, "list", "search")
				}
				if mode == cloudCutJSON {
					actions = actions[1:]
				}
				for _, action := range actions {
					refused(t, fmt.Sprintf("%s while %s", action, mode), w.route(action), http.StatusBadGateway, apierr.CodeIntegrationProviderRefused)
				}
				tools := []string{"read_file"}
				if mode != cloudBytesLimited {
					tools = append(tools, "search_files")
				}
				if mode == cloudCutJSON {
					tools = tools[1:]
				}
				for _, tool := range tools {
					got, err := w.tool(tool)
					refusedTool(t, fmt.Sprintf("%s while %s", tool, mode), got, err, apierr.CodeIntegrationProviderRefused)
				}
				if w.state() != connectionActive || w.status() != "connected" {
					t.Fatalf("%s ended the connection: %s", mode, w.state())
				}
				w.fake.set(cloudOK)
			}
			w.readsWhole()
		})
	}
}

func TestCloudReadSurvivesNoCopy(t *testing.T) {
	for _, provider := range cloudProviders() {
		t.Run(provider.name, func(t *testing.T) {
			w := newCloudWorld(t, provider)
			w.e.svc.SetChatSender(&fakeChatSender{})
			w.readsWhole()
			for _, mode := range []cloudMode{cloudTruncated, cloudAborted, cloudRateLimited, cloudGone, cloudUnauthorized} {
				w.fake.set(mode)
				for _, action := range []string{"content", "list", "search", "send"} {
					w.route(action)
				}
				for _, tool := range []string{"read_file", "search_files"} {
					_, _ = w.tool(tool)
				}
				w.fake.set(cloudOK)
				w.connect(time.Now().Add(time.Hour))
			}
			w.readsWhole()
			if _, err := w.e.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
				t.Fatal(err)
			}
			for _, needle := range []string{cloudContent, cloudFull[len(cloudFull)/2:]} {
				if files := filesHolding(t, w.e.dir, needle); len(files) != 0 {
					t.Errorf("the file's text is in the data directory: %v", files)
				}
				if strings.Contains(w.e.logs.String(), needle) {
					t.Errorf("the file's text is in the log: %s", w.e.logs.String())
				}
			}
			if strings.Contains(w.e.logs.String(), cloudProviderDetail) {
				t.Errorf("the provider's reply is in the log: %s", w.e.logs.String())
			}
		})
	}
}

func filesHolding(t *testing.T, dir, needle string) []string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var found []string
	database := false
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		database = database || path == db.FileName
		b, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(needle)) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !database {
		t.Fatal("the database is not in the data directory that was scanned")
	}
	return found
}
