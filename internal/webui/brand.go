package webui

import (
	"encoding/json"
	"html"
	"regexp"
)

const (
	pageFile     = "index.html"
	manifestFile = "manifest.webmanifest"
	productName  = "taskto.ai"
	builtQuery   = "built"
)

type Brand struct {
	Name    string
	IconURL string
}

var (
	pageTitle     = regexp.MustCompile(`(<title>)[^<]*(</title>)`)
	pageNames     = regexp.MustCompile(`(<meta name="(?:application-name|apple-mobile-web-app-title)" content=")[^"]*(")`)
	pageIcon      = regexp.MustCompile(`<link rel="icon"[^>]*>`)
	pageTouchIcon = regexp.MustCompile(`(<link rel="apple-touch-icon" href=")[^"]*(")`)
)

func (b Brand) apply(name string, f file) (file, error) {
	if b.Name == productName && b.IconURL == "" {
		return f, nil
	}
	if name == pageFile {
		return newFile(b.page(f.data)), nil
	}
	data, err := b.manifest(f.data)
	if err != nil {
		return f, err
	}
	return newFile(data), nil
}

func (b Brand) page(data []byte) []byte {
	between := func(pattern *regexp.Regexp, value string) {
		value = html.EscapeString(value)
		data = pattern.ReplaceAllFunc(data, func(match []byte) []byte {
			parts := pattern.FindSubmatch(match)
			return append(append(append([]byte{}, parts[1]...), value...), parts[2]...)
		})
	}
	if b.Name != productName {
		between(pageTitle, b.Name)
		between(pageNames, b.Name)
	}
	if b.IconURL != "" {
		data = pageIcon.ReplaceAllLiteral(data, []byte(`<link rel="icon" href="`+html.EscapeString(b.IconURL)+`?size=32" type="image/png" />`))
		between(pageTouchIcon, b.IconURL+"?size=180")
	}
	return data
}

type manifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

func (b Brand) manifest(data []byte) ([]byte, error) {
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if b.Name != productName {
		fields["name"], fields["short_name"] = b.Name, b.Name
	}
	if b.IconURL != "" {
		fields["icons"] = []manifestIcon{
			{Src: b.IconURL + "?size=192", Sizes: "192x192", Type: "image/png", Purpose: "any"},
			{Src: b.IconURL + "?size=512", Sizes: "512x512", Type: "image/png", Purpose: "any"},
		}
	}
	return json.Marshal(fields)
}
