package server

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/publish"
	"taskto.ai/taskto/internal/serverkey"
)

func TestPublicationDomainRequiresLiveProofHTTPSAndThePublicAudience(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const host = "proposal.example.com"
	now := time.Now()
	var proof string
	var during func()
	s := newStackWith(t, func(opts *Options) {
		opts.Auth.Key = key
		opts.Auth.PublicURL = publicOrigin
		opts.Auth.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
		opts.PublishClock = func() time.Time { return now }
		opts.PublishReady = func(svc *publish.Service) {
			svc.WithLookupTXT(func(_ context.Context, name string) ([]string, error) {
				if name != "_taskto."+host+"." {
					t.Fatalf("unexpected DNS name %s", name)
				}
				if during != nil {
					during()
				}
				return []string{proof}, nil
			})
		}
	})
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	s.put(s.bob.cookie, s.one, s.team, "proposal.md", "snapshot")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "proposal.md")
	base := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	route := base + "/domain?host=" + host
	for _, method := range []string{"GET", "POST", "DELETE"} {
		if code, _ := s.browser(s.carol.cookie, method, route, nil); code < 400 {
			t.Fatal("outsider", method, code)
		}
	}
	for _, name := range []string{"127.0.0.1", "com", "shared.localhost", "taskto.example.test", "some.example.com:443", "a..example.com", "*.example.com"} {
		if code, _ := s.browser(s.bob.cookie, "GET", base+"/domain?host="+name, nil); code != 400 {
			t.Fatal(name, code)
		}
	}
	request := func(path, domain, addr, proto string, want int) {
		t.Helper()
		rec := s.request("GET", path, nil, func(r *http.Request) {
			r.Host = domain
			r.RemoteAddr = addr + ":12345"
			r.Header.Set("X-Taskto-Publication", "1")
			r.Header.Set("X-Forwarded-Proto", proto)
		})
		if rec.Code != want {
			t.Fatalf("%s %s: got %d want %d", domain, path, rec.Code, want)
		}
		if strings.Contains(rec.Body.String(), p.token) {
			t.Fatal("exposed token")
		}
		if path == "/api/public/p/site" && want == 200 && (decode(rec)["content"] != "snapshot" || rec.Header().Get("X-Robots-Tag") == "" || rec.Header().Get("Set-Cookie") != "") {
			t.Fatal("unexpected public response")
		}
		if policy := rec.Header().Get("Content-Security-Policy"); path == "/p/site" && want == 200 && policy != "frame-src data:" {
			t.Fatalf("the page on its own domain has the policy %q", policy)
		}
	}
	read := func(status int) { request("/api/public/p/site", host, "127.0.0.1", "https", status) }
	read(404)
	code, d := s.browser(s.bob.cookie, "GET", route, nil)
	if code != 200 || d["target"] != "taskto.example.test" || d["verified"] != false {
		t.Fatal(code, d)
	}
	verify := func(status int) {
		t.Helper()
		if code, body := s.browser(s.bob.cookie, "POST", route, map[string]any{}); code != status {
			t.Fatal(code, body)
		}
	}
	verify(400)
	if s.auditCount("publication_access_changed") != 0 {
		t.Fatal("refused connection was audited")
	}
	proof = d["value"].(string)
	during = func() { s.exec("UPDATE workspaces SET public_links='off' WHERE id=?", s.one) }
	verify(403)
	during = nil
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	read(404)
	during = func() { s.exec("UPDATE publications SET revision=revision+1 WHERE id=?", p.id) }
	verify(http.StatusConflict)
	read(404)
	during = nil
	verify(204)
	if s.auditCount("publication_access_changed") != 1 {
		t.Fatal("connection not audited")
	}
	request("/", host, "127.0.0.1", "https", 302)
	request("/p/site", host, "127.0.0.1", "https", 200)
	request("/api/me", host, "127.0.0.1", "https", 404)
	request("/api/public/p/site", host, "127.0.0.1", "http", 404)
	request("/api/public/p/site", host, "192.0.2.1", "https", 404)
	request("/api/public/p/site", "other.example.com", "127.0.0.1", "https", 404)
	for range 121 {
		request("/assets/main-abc.js", host, "127.0.0.1", "https", 200)
	}
	request("/p/site", host, "127.0.0.1", "https", 200)
	head := s.request(http.MethodHead, "/api/public/p/site", nil, func(r *http.Request) {
		r.Host = host
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Taskto-Publication", "1")
		r.Header.Set("X-Forwarded-Proto", "https")
	})
	if head.Code != 200 || s.scalar("SELECT views FROM publications") != 0 {
		t.Fatal("HEAD counted a view or failed", head.Code)
	}
	read(200)
	if s.scalar("SELECT views FROM publications") != 1 {
		t.Fatal("GET did not count one view")
	}
	now = now.Add(25 * time.Hour)
	request("/assets/main-abc.js", host, "127.0.0.1", "https", 404)
	read(404)
	verify(204)
	if code, _ := s.browser(s.bob.cookie, "DELETE", base+"/domain", nil); code != 204 {
		t.Fatal(code)
	}
	read(404)
	verify(204)
	if code, _ := s.browser(s.bob.cookie, "PATCH", base, map[string]any{"access": "team"}); code != 204 {
		t.Fatal(code)
	}
	read(404)
	if s.scalar("SELECT count(*) FROM publication_domains") != 0 {
		t.Fatal("domain survived private audience")
	}
	verify(404)
}
