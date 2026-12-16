package publish

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

const maxFiles = 64
const bundleLimit = 8 << 20

type SnapshotFile struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Data string `json:"data"`
}

type AssetList struct {
	Assets []string `json:"assets" apitypes:"nonnull"`
}

type snapshot struct {
	knowledge.Doc
	files  []byte
	assets string
}

var media = map[string]string{
	".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript",
	".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".woff2": "font/woff2",
}

func mediaType(name string) string { return media[strings.ToLower(path.Ext(name))] }

func validAsset(sp access.Space, subject, name string) bool {
	typ := mediaType(name)
	return typ != "" && access.CheckName(name) == nil && !strings.ContainsAny(name, "%:?#") &&
		name != path.Base(subject) && !knowledge.IsPersonalFile(sp, path.Join(path.Dir(subject), name)) &&
		(mediaType(subject) == "text/html" || knowledge.IsMarkdown(subject) && strings.HasPrefix(typ, "image/"))
}

func (s *Service) file(ctx context.Context, sp access.Space, name, at string, limit int64) (knowledge.Doc, error) {
	entry, f, err := s.docs.StreamUpTo(ctx, sp, name, at, limit)
	if errors.Is(err, knowledge.ErrTooLarge) {
		return knowledge.Doc{}, errBundleLarge
	}
	if err != nil {
		return knowledge.Doc{}, err
	}
	defer func() { _ = f.Close() }()
	if entry.Size > limit {
		return knowledge.Doc{}, errBundleLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return knowledge.Doc{}, errBundleLarge
	}
	return knowledge.Doc{Entry: entry, Content: data}, err
}

func (s *Service) snapshot(ctx context.Context, sp access.Space, subject string, assets []string) (snapshot, error) {
	var snap snapshot
	typ := mediaType(subject)
	markdown := knowledge.IsMarkdown(subject)
	if knowledge.IsPersonalFile(sp, subject) || len(assets) > maxFiles || (!markdown && typ != "text/html" && typ != "application/pdf" && !strings.HasPrefix(typ, "image/")) {
		return snap, errInvalid
	}
	if assets == nil {
		assets = []string{}
	}
	manifest, err := json.Marshal(assets)
	if err != nil {
		return snap, err
	}
	snap.assets = string(manifest)
	ctx = knowledge.WikiContext(ctx, sp)
	var head string
	if len(assets) > 0 {
		head, err = s.docs.Head(ctx, sp)
		if err != nil {
			return snap, err
		}
	}
	remaining := int64(bundleLimit)
	files := []SnapshotFile{}
	if markdown {
		snap.Doc, err = s.docs.ReadText(ctx, sp, subject, head, MaxSnapshot)
		if err != nil {
			return snap, err
		}
		if len(snap.Content) > MaxSnapshot {
			return snap, errTooLarge
		}
		remaining -= int64(len(snap.Content))
	}
	seen := map[string]bool{}
	for i, name := range append([]string{path.Base(subject)}, assets...) {
		if i == 0 && markdown {
			continue
		}
		if i > 0 && (!validAsset(sp, subject, name) || seen[name]) {
			return snap, errInvalid
		}
		seen[name] = true
		full := subject
		if i > 0 {
			full = path.Join(path.Dir(subject), name)
		}
		doc, err := s.file(ctx, sp, full, head, remaining)
		if err != nil {
			return snap, err
		}
		if i == 0 {
			snap.Entry = doc.Entry
		}
		remaining -= int64(len(doc.Content))
		files = append(files, SnapshotFile{Name: name, Type: mediaType(name), Data: base64.StdEncoding.EncodeToString(doc.Content)})
	}
	if len(files) > 0 {
		snap.files, err = json.Marshal(files)
	}
	return snap, err
}

var cssURL = regexp.MustCompile(`(?i)(?:url\(\s*|@import\s+)["']?([^"')\s]+)`)
var mdImage = regexp.MustCompile(`!\[[^\]\n]*\]\(([^)\s]+)`)

func references(doc knowledge.Doc, add func(string)) {
	matches := func(re *regexp.Regexp, data []byte) {
		for _, m := range re.FindAllSubmatch(data, maxFiles*4) {
			add(string(m[1]))
		}
	}
	switch {
	case knowledge.IsMarkdown(doc.Path):
		matches(mdImage, doc.Content)
	case mediaType(doc.Path) == "text/css":
		matches(cssURL, doc.Content)
	case mediaType(doc.Path) == "text/html":
		z := html.NewTokenizer(bytes.NewReader(doc.Content))
		style := false
		for {
			switch z.Next() {
			case html.ErrorToken:
				return
			case html.TextToken:
				if style {
					matches(cssURL, z.Text())
				}
			case html.EndTagToken:
				style = false
			case html.StartTagToken, html.SelfClosingTagToken:
				tok := z.Token()
				style = tok.Data == "style"
				for _, a := range tok.Attr {
					if a.Key == "style" {
						matches(cssURL, []byte(a.Val))
					}
					if a.Key == "src" || a.Key == "href" && (tok.Data == "link" || tok.Data == "a") {
						add(a.Val)
					}
				}
			}
		}
	}
}

func (s *Service) discover(ctx context.Context, sp access.Space, subject string, site bool) (AssetList, error) {
	out := AssetList{Assets: []string{}}
	if access.CheckName(subject) != nil || knowledge.IsPersonalFile(sp, subject) || !knowledge.IsMarkdown(subject) && mediaType(subject) != "text/html" {
		return out, errInvalid
	}
	ctx = knowledge.WikiContext(ctx, sp)
	dir := path.Dir(subject)
	if site {
		if dir == "." || path.Base(subject) != "index.html" {
			return out, errInvalid
		}
		page, err := s.docs.List(ctx, sp, dir, "", maxFiles+1)
		if err != nil {
			return out, err
		}
		if page.Next != "" {
			return out, errBundleLarge
		}
		for _, e := range page.Docs {
			name := strings.TrimPrefix(e.Path, dir+"/")
			if validAsset(sp, subject, name) {
				out.Assets = append(out.Assets, name)
			}
		}
		if len(out.Assets) > maxFiles {
			return out, errBundleLarge
		}
		return out, nil
	}
	pending := []string{path.Base(subject)}
	seen := map[string]bool{}
	remaining := int64(bundleLimit)
	for i := 0; i < len(pending); i++ {
		name := pending[i]
		full := path.Join(dir, name)
		if i == 0 {
			full = subject
		}
		doc, err := s.file(ctx, sp, full, "", remaining)
		if i != 0 && errors.Is(err, knowledge.ErrNotFound) {
			continue
		}
		if err != nil {
			return out, err
		}
		remaining -= int64(len(doc.Content))
		if i != 0 {
			out.Assets = append(out.Assets, name)
		}
		references(doc, func(ref string) {
			if len(pending) > maxFiles || len(ref) > MaxSubject {
				return
			}
			u, err := url.Parse(ref)
			if err != nil || u.IsAbs() || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") {
				return
			}
			rel := path.Join(path.Dir(name), u.Path)
			if validAsset(sp, subject, rel) && !seen[rel] {
				seen[rel] = true
				pending = append(pending, rel)
			}
		})
	}
	slices.Sort(out.Assets)
	return out, nil
}

func (s *Service) handleAssets(w http.ResponseWriter, r *http.Request) {
	sp := spaceOf(r)
	q := r.URL.Query()
	list, err := s.discover(r.Context(), sp, q.Get("subject"), q.Get("site") == "true")
	if err == nil {
		err = s.spaces.Snapshot(r.Context(), func(_ *access.Checker, tx *sql.Tx) error { return s.mayWrite(r.Context(), tx, caller(r), sp) })
	}
	reply(w, r, http.StatusOK, list, err)
}

func formatOf(kind, name string) string {
	if kind != KindDocument || knowledge.IsMarkdown(name) {
		return ""
	}
	switch mediaType(name) {
	case "text/html":
		if path.Base(name) == "index.html" && path.Dir(name) != "." {
			return "site"
		}
		return "html"
	case "application/pdf":
		return "pdf"
	default:
		return "image"
	}
}
