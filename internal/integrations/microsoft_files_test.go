package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestGraphBrowseAndPinnedPaging(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing bearer token")
		}
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1.0/drives/d!1/root/children":
			if r.URL.Query().Get("$skiptoken") == "" {
				fmt.Fprint(w, `{"value":[{"id":"i!2","name":"Folder","folder":{}}],"@odata.nextLink":"https://evil.example/other?$skiptoken=next&bad=ignored"}`)
			} else {
				if r.URL.Query().Get("$skiptoken") != "next" || r.URL.Query().Has("bad") {
					t.Error("unexpected paging query")
				}
				fmt.Fprint(w, `{"value":[]}`)
			}
		case "/v1.0/drives/d!1/items/i!2":
			fmt.Fprint(w, `{"id":"i!2","name":"Folder","folder":{}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := graphReader{NewClient(microsoftOAuth{}, map[string]string{microsoftLibrariesSetting: "d!1"}, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), "synthetic"}
	ctx := context.Background()
	sites, err := g.list(ctx, "sites", "")
	if err != nil || len(sites.Items) != 1 {
		t.Fatalf("sites: %+v %v", sites, err)
	}
	items, err := g.list(ctx, sites.Items[0].ID, "")
	if err != nil || len(items.Items) != 1 || items.Next != "next" {
		t.Fatalf("items: %+v %v", items, err)
	}
	item, err := g.item(ctx, items.Items[0].ID)
	if err != nil || item.Name != "Folder" {
		t.Fatalf("item: %+v %v", item, err)
	}
	_, err = g.list(ctx, sites.Items[0].ID, items.Next)
	if err != nil {
		t.Fatal(err)
	}
	if paths[len(paths)-1] != "/v1.0/drives/d!1/root/children" {
		t.Fatal(paths)
	}
}
func TestGraphIdentityAndPagingValidation(t *testing.T) {
	id := graphItemID("a!b", "c!d")
	d, i, ok := graphParseItemID(id)
	if !ok || d != "a!b" || i != "c!d" || id == graphItemID("a", "b!c!d") {
		t.Fatal(id, d, i)
	}
	for _, bad := range []string{"item:a:b", "item:Li4:YS9i", "item:YQ:Yg:extra", graphItemID(".", "item"), graphItemID("drive", "..")} {
		if _, _, ok := graphParseItemID(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"https://example/?$skiptoken=a&$skiptoken=b", "https://example/?other=x", "https://example/?$skiptoken=%zz"} {
		if _, ok := graphPage(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestGraphSearch(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.EscapedPath() != "/v1.0/me/drive/root/search(q='a%27%27b%2Fc%3F')" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Errorf("unexpected request %s", r.URL.String())
		}
		if r.URL.Query().Get("$top") != "100" {
			t.Error("missing bound")
		}
		if calls == 1 {
			fmt.Fprint(w, `{"value":[{"id":"item","name":"File","parentReference":{"driveId":"drive"}},{"id":"item","name":"File","parentReference":{"driveId":"drive"}}],"@odata.nextLink":"https://evil.example/?$skiptoken=next"}`)
		} else {
			if r.URL.Query().Get("$skiptoken") != "next" {
				t.Error("paging token not forwarded")
			}
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()
	g := graphReader{NewClient(stripe{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), "synthetic"}
	list, err := g.search(context.Background(), "a'b/c?", "")
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != graphItemID("drive", "item") || list.Next != "next" {
		t.Fatalf("search: %+v %v", list, err)
	}
	if _, err = g.search(context.Background(), "a'b/c?", list.Next); !errors.Is(err, errFileRefused) || calls != 2 {
		t.Fatalf("throttling: %v, calls %d", err, calls)
	}
}

func TestGraphSearchRejectsInvalidResults(t *testing.T) {
	body := `{"value":[{"id":"item","name":"File"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
	defer srv.Close()
	g := graphReader{NewClient(stripe{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), "synthetic"}
	if _, err := g.search(context.Background(), "x", ""); !errors.Is(err, errFileRefused) {
		t.Fatal("accepted item without drive identity", err)
	}
	body = `{"value":[` + strings.Repeat(`{"id":"i","name":"n","parentReference":{"driveId":"d"}},`, 100) + `{"id":"i","name":"n","parentReference":{"driveId":"d"}}]}`
	if _, err := g.search(context.Background(), "x", ""); !errors.Is(err, errFileRefused) {
		t.Fatal("accepted more than 100 results", err)
	}
}

func TestGraphSearchSharePointDrive(t *testing.T) {
	body := `{"value":[{"id":"item","name":"File"},{"id":"item","name":"File"}],"@odata.nextLink":"https://evil.example/?$skiptoken=next&extra=ignored"}`
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.EscapedPath() != "/v1.0/drives/d!1/root/search(q='a%27%27b%2Fc')" || r.Header.Get("Authorization") != "Bearer synthetic" || r.URL.Query().Get("$top") != "100" || r.URL.Query().Has("extra") {
			t.Errorf("unexpected request %s", r.URL.String())
		}
		if calls == 2 && r.URL.Query().Get("$skiptoken") != "next" {
			t.Error("missing paging token")
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	g := graphReader{NewClient(stripe{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), "synthetic"}
	list, err := g.searchDrive(context.Background(), "d!1", "a'b/c", "")
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != graphItemID("d!1", "item") || list.Next != "next" {
		t.Fatalf("search: %+v %v", list, err)
	}
	if _, err = g.searchDrive(context.Background(), "d!1", "a'b/c", list.Next); err != nil {
		t.Fatal(err)
	}
	body = `{"value":[{"id":"item","name":"File","parentReference":{"driveId":"other"}}]}`
	if _, err = g.searchDrive(context.Background(), "d!1", "a'b/c", ""); !errors.Is(err, errFileRefused) {
		t.Fatal("accepted conflicting drive", err)
	}
	before := calls
	if _, err = g.searchDrive(context.Background(), "../bad", "x", ""); !errors.Is(err, errFileRefused) || calls != before {
		t.Fatal("accepted invalid drive", err)
	}
}

func TestMicrosoftScopedSearch(t *testing.T) {
	var calls atomic.Int32
	skip := strings.Repeat("n", 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if r.URL.EscapedPath() != "/v1.0/drives/d!1/root/search(q='words')" || (call == 2 && r.URL.Query().Get("$skiptoken") != skip) {
			t.Errorf("unexpected request %s", r.URL.String())
		}
		fmt.Fprintf(w, `{"value":[{"id":"item","name":"File"}],"@odata.nextLink":"https://evil.example/?$skiptoken=%s"}`, skip)
	}))
	defer srv.Close()
	c := NewClient(microsoftOAuth{}, map[string]string{microsoftLibrariesSetting: "d!1,d!2"}, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://")))
	provider := microsoftOAuth{}
	scope := graphContainerID("drive", "d!1")
	list, err := searchFiles(t.Context(), provider, c, "synthetic", "words", scope, "")
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != graphItemID("d!1", "item") || len(list.Next) != 2092 {
		t.Fatalf("first page: %+v %v", list, err)
	}
	if _, err := searchFiles(t.Context(), provider, c, "synthetic", "words", scope, list.Next); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ query, scope, page string }{
		{"changed", scope, list.Next},
		{"words", graphContainerID("drive", "d!2"), list.Next},
		{"words", scope, "next"},
		{"words", scope, list.Next + "x"},
		{"words", graphContainerID("drive", "other"), ""},
		{"words", "my-files", ""},
	} {
		if _, err := searchFiles(t.Context(), provider, c, "synthetic", tc.query, tc.scope, tc.page); err == nil {
			t.Errorf("accepted invalid search %+v", tc)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("invalid search reached Graph: %d calls", calls.Load())
	}
	c.librariesValid = false
	if _, err := provider.SearchScope(t.Context(), c, "synthetic", "words", scope, ""); err == nil || calls.Load() != 2 {
		t.Fatal("invalid configuration reached Graph")
	}
}

func TestGraphSharedWithMe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0/me/drive/sharedWithMe" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		_, _ = w.Write([]byte(`{"value":[{"id":"shortcut","remoteItem":{"id":"folder","name":"Shared folder","parentReference":{"driveId":"remote-drive"},"folder":{}}}],"@odata.nextLink":"https://untrusted.invalid/?%24skiptoken=next"}`))
	}))
	defer srv.Close()
	g := graphReader{NewClient(microsoftOAuth{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), "synthetic"}
	list, err := g.list(t.Context(), "shared-with-me", "")
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != graphItemID("remote-drive", "folder") || list.Items[0].Kind != "folder" || list.Next != "next" {
		t.Fatalf("shared: %+v %v", list, err)
	}
}
