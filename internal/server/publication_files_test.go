package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPublicationFilesStayInTheirFolderAndInTheApprovedSnapshot(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	base := s.publications(s.one, s.team, "")
	const subject = "site/index.html"
	for name, body := range map[string]string{
		subject:       `<script src="app.js"></script><link href="css/page.css"><a href="./page.html">page</a><img src="../secret.png"><img src="%2e%2e/secret.png"><img src="https://outside.invalid/secret.png">`,
		"site/app.js": "one()", "site/css/page.css": "body{background:url('../img.png')}", "site/page.html": "next", "site/img.png": "photo", "site/unlinked.html": "unlinked", "secret.png": "secret",
	} {
		s.putFile(s.bob.cookie, s.one, s.team, name, []byte(body))
	}
	url := base + "/assets?subject=" + subject
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, url, nil); code != 404 {
		t.Fatal(code)
	}
	for query, want := range map[string]string{"": "[app.js css/page.css img.png page.html]", "&site=true": "[app.js css/page.css img.png page.html unlinked.html]"} {
		if code, body := s.browser(s.bob.cookie, http.MethodGet, url+query, nil); code != 200 || fmt.Sprint(body["assets"]) != want {
			t.Fatalf("%d %v", code, body)
		}
	}
	req := map[string]any{"kind": "document", "subject": subject}
	for _, name := range []string{"../secret.png", "/secret.png", "%2e%2e/secret.png", "..\\secret.png", "https://outside.invalid/secret.png", ".git/secret.png", "app.js?x", "index.html"} {
		req["assets"] = []string{name}
		if code, body := s.browser(s.bob.cookie, http.MethodPost, base, req); code != 400 || body["code"] != "publication_invalid" {
			t.Fatalf("%s: %d %v", name, code, body)
		}
	}
	if s.auditCount("publication_created") != 0 {
		t.Fatal("recorded refused publication")
	}
	req["assets"] = []string{"app.js", "page.html"}
	code, body := s.browser(s.bob.cookie, http.MethodPost, base, req)
	if code != 201 {
		t.Fatalf("%d %v", code, body)
	}
	link := body["url"].(string)
	p := published{id: id(body["publication"].(map[string]any)["id"]), token: link[strings.LastIndex(link, "/")+1:]}
	page := decode(s.read(p.token))
	if page["format"] != "site" || len(page["files"].([]any)) != 3 || strings.Contains(fmt.Sprint(page), "img.png") {
		t.Fatal(page)
	}
	if code := s.update(p); code != 204 {
		t.Fatal(code)
	}
	s.exec(`INSERT INTO document_removals (space_id,space_generation,path) SELECT space_id,space_generation,'site/app.js' FROM publications WHERE id=?`, p.id)
	s.gone(p.token)
	if code := s.update(p); code != 404 {
		t.Fatal(code)
	}
	if code, list := s.browser(s.bob.cookie, http.MethodGet, base, nil); code != 200 || list["publications"].([]any)[0].(map[string]any)["ended"] != true {
		t.Fatal(code, list)
	}
}

func TestPublicationFilesKeepAttachmentsPrivateAndServeBinaryCopies(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	for name, format := range map[string]string{"file.pdf": "pdf", "picture.png": "image", "info.htm": "html"} {
		s.putFile(s.bob.cookie, s.one, s.team, name, []byte("copy"))
		p := s.mustPublish(s.bob.cookie, s.one, s.team, name)
		page := decode(s.read(p.token))
		if page["format"] != format || page["files"].([]any)[0].(map[string]any)["data"] != "Y29weQ==" {
			t.Fatal(page)
		}
	}
	s.put(s.bob.cookie, s.one, s.bob.private, "note.md", "![image](attachments/2026-01-01/file.png)")
	s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.bob.private, ""), map[string]any{"kind": "document", "subject": "note.md", "assets": []string{"attachments/2026-01-01/file.png"}}, 400, "publication_invalid")
}
