package server

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/linkpreview"
)

type previewWeb struct {
	hits atomic.Int32
	png  []byte
}

func (p *previewWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	p.hits.Add(1)
	h := http.Header{}
	var body []byte
	switch r.URL.Path {
	case "/page":
		h.Set("Content-Type", "text/html; charset=utf-8")
		body = []byte(`<head><title>Hello</title><meta property="og:description" content="A page"><meta property="og:image" content="/pic.png"></head>`)
	case "/pic.png":
		h.Set("Content-Type", "image/png")
		body = p.png
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func previewStack(t *testing.T) (*stack, *previewWeb) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	web := &previewWeb{png: buf.Bytes()}
	s := newStackWith(t, func(o *Options) {
		o.LinkPreview = linkpreview.New(linkpreview.Options{Policy: egress.MustParse("public"), Transport: web})
	})
	return s, web
}

func previewPath(ws int64, kind, target string) string {
	return fmt.Sprintf("/api/workspaces/%d/link-preview%s?url=%s", ws, kind, url.QueryEscape(target))
}

func TestAMemberGetsACardAndAPictureThroughTheServer(t *testing.T) {
	s, web := previewStack(t)
	code, body := s.browser(s.alice.cookie, http.MethodGet, previewPath(s.one, "", "https://example.org/page"), nil)
	if code != http.StatusOK || body["title"] != "Hello" || body["description"] != "A page" || body["image"] != "https://example.org/pic.png" || body["host"] != "example.org" {
		t.Fatalf("card = %d %v", code, body)
	}
	rec := s.request(http.MethodGet, previewPath(s.one, "/image", "https://example.org/pic.png"), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("picture = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"Content-Security-Policy":      "default-src 'none'; sandbox",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Referrer-Policy":              "no-referrer",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if web.hits.Load() != 2 {
		t.Fatalf("the web was reached %d times", web.hits.Load())
	}
}

func TestPreviewsNeedALoginAndAMembership(t *testing.T) {
	s, web := previewStack(t)
	for _, kind := range []string{"", "/image"} {
		if code, _ := s.browser("", http.MethodGet, previewPath(s.one, kind, "https://example.org/page"), nil); code != http.StatusUnauthorized {
			t.Errorf("%q without a login = %d", kind, code)
		}
		if code, _ := s.browser(s.bob.cookie, http.MethodGet, previewPath(s.two, kind, "https://example.org/page"), nil); code != http.StatusNotFound && code != http.StatusForbidden {
			t.Errorf("%q for a non-member = %d", kind, code)
		}
	}
	if web.hits.Load() != 0 {
		t.Fatalf("the web was reached %d times for people who may not ask", web.hits.Load())
	}
}

func TestPreviewsRefuseWhatIsNotAPublicWebAddress(t *testing.T) {
	s, _ := previewStack(t)
	cases := map[string]string{
		"file:///etc/passwd":            "link_preview_url",
		"https://user@example.org/":     "link_preview_url",
		"https://example.org:6379/":     "link_preview_url",
		"":                              "link_preview_url",
		"https://example.org/missing":   "link_preview_unavailable",
		"https://example.org/page#part": "",
	}
	for target, want := range cases {
		code, body := s.browser(s.alice.cookie, http.MethodGet, previewPath(s.one, "", target), nil)
		if want == "" {
			if code != http.StatusOK {
				t.Errorf("%q = %d %v", target, code, body)
			}
			continue
		}
		if body["code"] != want {
			t.Errorf("%q = %d %v, want %s", target, code, body, want)
		}
	}
	plain := newStack(t)
	for _, target := range []string{"http://127.0.0.1/x", "http://169.254.169.254/latest/meta-data", "http://[::1]/"} {
		for _, kind := range []string{"", "/image"} {
			if code, body := plain.browser(plain.alice.cookie, http.MethodGet, previewPath(plain.one, kind, target), nil); body["code"] != "link_preview_refused" {
				t.Errorf("%s%s = %d %v", target, kind, code, body)
			}
		}
	}
}

func TestPreviewsAreLimitedPerPerson(t *testing.T) {
	s, _ := previewStack(t)
	path := previewPath(s.one, "", "https://example.org/page")
	for range linkPreviewPerMinute {
		if code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK {
			t.Fatalf("within the limit = %d %v", code, body)
		}
	}
	code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusTooManyRequests || body["code"] != "link_preview_rate_limited" {
		t.Fatalf("over the limit = %d %v", code, body)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, path, nil); code != http.StatusOK {
		t.Fatalf("another person's turn = %d", code)
	}
}
