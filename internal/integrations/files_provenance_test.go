package integrations

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/egress"
)

func fixedRetrieval(e *env) string {
	at := time.Now().UTC().Truncate(time.Second)
	e.svc.now = func() time.Time { return at }
	return at.Format(timeFormat)
}

func expectProvenance(t *testing.T, where string, got FileProvenance, ref, source string, modified *string, retrieved string) {
	t.Helper()
	if got.Ref != ref || got.Source != source || got.RetrievedAt != retrieved {
		t.Fatalf("%s: provenance = %+v, want ref %q, source %q, retrieved %q", where, got, ref, source, retrieved)
	}
	switch {
	case modified == nil && got.ModifiedAt != nil:
		t.Fatalf("%s: modified time %q made up where the provider reported none", where, *got.ModifiedAt)
	case modified != nil && (got.ModifiedAt == nil || *got.ModifiedAt != *modified):
		t.Fatalf("%s: modified time = %v, want %q", where, got.ModifiedAt, *modified)
	}
}

func sourceName(t *testing.T, e *env, ws, user int64) string {
	t.Helper()
	sources, err := e.svc.FileSources(context.Background(), ws, user)
	if err != nil || len(sources) != 1 || sources[0].Name == "" {
		t.Fatalf("sources = %+v, %v", sources, err)
	}
	return sources[0].Name
}

func TestSearchResultCarriesRefModifiedAndRetrievedAt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer owner-token" {
			http.Error(w, "refused", http.StatusNotFound)
			return
		}
		switch {
		case r.URL.Path == "/drive/v3/files":
			fmt.Fprint(w, `{"files":[
				{"id":"dated","name":"Plan.txt","mimeType":"text/plain","modifiedTime":"2026-03-04T05:06:07.890Z"},
				{"id":"offset","name":"Other.txt","mimeType":"text/plain","modifiedTime":"2026-03-04T08:06:07+03:00"},
				{"id":"undated","name":"Note.txt","mimeType":"text/plain"},
				{"id":"garbled","name":"Odd.txt","mimeType":"text/plain","modifiedTime":"yesterday"}]}`)
		case r.URL.Query().Get("alt") == "media":
			fmt.Fprint(w, "text")
		case strings.HasSuffix(r.URL.Path, "/dated"):
			fmt.Fprint(w, `{"id":"dated","name":"Plan.txt","mimeType":"text/plain","modifiedTime":"2026-03-04T05:06:07.890Z"}`)
		case strings.HasSuffix(r.URL.Path, "/slides"):
			fmt.Fprint(w, `{"id":"slides","name":"Deck","mimeType":"application/vnd.google-apps.presentation","modifiedTime":"2026-03-04T05:06:07.890Z"}`)
		case strings.HasSuffix(r.URL.Path, "/undated"):
			fmt.Fprint(w, `{"id":"undated","name":"Note.txt","mimeType":"text/plain"}`)
		default:
			http.Error(w, "missing", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))}})
	owner, ws := e.setup()
	integration, _ := setupDriveOAuth(t, e, owner, ws)
	if err := e.store.write(context.Background(), func(tx *sql.Tx) error {
		_, err := e.store.saveConnection(context.Background(), tx, ws, integration, owner.id, newConnection{subject: "s", label: "owner@example.com", scopes: []string{driveScope}, token: &oauth2.Token{AccessToken: "owner-token", Expiry: time.Now().Add(time.Hour)}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	retrieved := fixedRetrieval(e)
	source := sourceName(t, e, ws, owner.id)
	ctx := context.Background()
	modified, offset := "2026-03-04T05:06:07.890Z", "2026-03-04T05:06:07.000Z"
	list, err := e.svc.SearchFilesSourced(ctx, ws, integration, owner.id, "plan", "", "")
	if err != nil || len(list.Items) != 4 {
		t.Fatalf("search = %+v, %v", list, err)
	}
	want := map[string]*string{"dated": &modified, "offset": &offset, "undated": nil, "garbled": nil}
	for _, item := range list.Items {
		expectProvenance(t, "search "+item.ID, item.FileProvenance, FileRef(integration, item.ID), source, want[item.ID], retrieved)
	}
	read, err := e.svc.ReadFileSourced(ctx, ws, integration, owner.id, "dated")
	if err != nil || read.Text != "text" || !read.HasText {
		t.Fatalf("read = %+v, %v", read, err)
	}
	expectProvenance(t, "read dated", read.FileProvenance, FileRef(integration, "dated"), source, &modified, retrieved)
	read, err = e.svc.ReadFileSourced(ctx, ws, integration, owner.id, "undated")
	if err != nil {
		t.Fatal(err)
	}
	expectProvenance(t, "read undated", read.FileProvenance, FileRef(integration, "undated"), source, nil, retrieved)
	read, err = e.svc.ReadFileSourced(ctx, ws, integration, owner.id, "slides")
	if err != nil || read.HasText || strings.Contains(read.Text, "Deck") {
		t.Fatalf("a presentation's read = %+v, %v: it returned no text of the file", read, err)
	}
	expectProvenance(t, "read slides", read.FileProvenance, FileRef(integration, "slides"), source, &modified, retrieved)
	other := e.invite(owner, ws, "other@example.com", "member")
	if _, err := e.svc.SearchFilesSourced(ctx, ws, integration, other.id, "plan", "", ""); err == nil {
		t.Fatal("a member with no connection searched the owner's files")
	}
	if _, err := e.svc.ReadFileSourced(ctx, ws, integration, other.id, "dated"); err == nil {
		t.Fatal("a member with no connection read the owner's file")
	}
}

func TestMicrosoftResultsCarryProvenance(t *testing.T) {
	const clientID = "01234567-89ab-cdef-0123-456789abcdef"
	transport := graphContentTransport(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, ""
		headers := make(http.Header)
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			headers.Set("Content-Type", "application/json")
			body = `{"access_token":"owner-token","refresh_token":"refresh-token","token_type":"Bearer","expires_in":3600,"scope":"openid email offline_access User.Read Files.Read.All Sites.Read.All"}`
		case r.URL.Host != graphHost:
			body = "hello"
		case r.Header.Get("Authorization") != "Bearer owner-token":
			status = http.StatusNotFound
		case r.URL.Path == "/v1.0/me":
			body = `{"id":"subject","mail":"owner@example.test"}`
		case strings.Contains(r.URL.Path, "/root/search("):
			body = `{"value":[
				{"id":"item","name":"note.txt","lastModifiedDateTime":"2026-05-06T07:08:09.1234567Z","parentReference":{"driveId":"library"},"file":{"mimeType":"text/plain"}},
				{"id":"bare","name":"bare.txt","parentReference":{"driveId":"library"},"file":{"mimeType":"text/plain"}}]}`
		case r.URL.Path == "/v1.0/drives/library/items/item":
			body = `{"id":"item","name":"note.txt","lastModifiedDateTime":"2026-05-06T07:08:09.1234567Z","file":{"mimeType":"text/plain"}}`
		case r.URL.Path == "/v1.0/drives/library/items/bare":
			body = `{"id":"bare","name":"bare.txt","file":{"mimeType":"text/plain"}}`
		case strings.HasSuffix(r.URL.Path, "/content"):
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
	body["settings"] = map[string]string{SettingClientID: clientID, microsoftDownloadHostsSetting: "download.example.test", microsoftLibrariesSetting: "library"}
	in := e.create(owner, ws, body)
	base := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	shared := e.sharedSpace(owner, ws, "Shared")
	expect(t, owner.do(http.MethodPut, base+"/spaces", map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	start, cookie := beginDriveOAuth(t, owner, base+"/connect")
	expect(t, finishDriveOAuth(e, owner.cookie, cookie, start.Query().Get("state")), http.StatusOK)
	retrieved := fixedRetrieval(e)
	source := sourceName(t, e, ws, owner.id)
	ctx := context.Background()
	modified := "2026-05-06T07:08:09.123Z"
	list, err := e.svc.SearchFilesSourced(ctx, ws, in.ID, owner.id, "note", graphContainerID("drive", "library"), "")
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("search = %+v, %v", list, err)
	}
	expectProvenance(t, "search dated", list.Items[0].FileProvenance, FileRef(in.ID, graphItemID("library", "item")), source, &modified, retrieved)
	expectProvenance(t, "search bare", list.Items[1].FileProvenance, FileRef(in.ID, graphItemID("library", "bare")), source, nil, retrieved)
	read, err := e.svc.ReadFileSourced(ctx, ws, in.ID, owner.id, graphItemID("library", "item"))
	if err != nil || read.Text != "hello" || !read.HasText {
		t.Fatalf("read = %+v, %v", read, err)
	}
	expectProvenance(t, "read dated", read.FileProvenance, FileRef(in.ID, graphItemID("library", "item")), source, &modified, retrieved)
	read, err = e.svc.ReadFileSourced(ctx, ws, in.ID, owner.id, graphItemID("library", "bare"))
	if err != nil {
		t.Fatal(err)
	}
	expectProvenance(t, "read bare", read.FileProvenance, FileRef(in.ID, graphItemID("library", "bare")), source, nil, retrieved)
}
