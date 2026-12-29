package linkpreview

import (
	"bytes"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	maxTitleRunes       = 160
	maxDescriptionRunes = 320
	maxSiteRunes        = 80
)

func readPage(body []byte, contentType string, base *url.URL) Card {
	reader, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return Card{}
	}
	meta := map[string]string{}
	var title string
	tokens := html.NewTokenizer(reader)
	inTitle := false
scan:
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			break scan
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tokens.TagName()
			switch string(name) {
			case "meta":
				if hasAttr {
					key, value := metaEntry(tokens)
					if key != "" {
						if _, seen := meta[key]; !seen {
							meta[key] = value
						}
					}
				}
			case "title":
				inTitle = title == ""
			case "body":
				break scan
			}
		case html.TextToken:
			if inTitle {
				title += string(tokens.Text())
			}
		case html.EndTagToken:
			name, _ := tokens.TagName()
			switch string(name) {
			case "title":
				inTitle = false
			case "head":
				break scan
			}
		}
	}
	card := Card{
		Title:       tidy(first(meta["og:title"], meta["twitter:title"], title), maxTitleRunes),
		Description: tidy(first(meta["og:description"], meta["twitter:description"], meta["description"]), maxDescriptionRunes),
		Site:        tidy(meta["og:site_name"], maxSiteRunes),
	}
	card.Image = imageOf(first(meta["og:image"], meta["og:image:url"], meta["twitter:image"]), base)
	return card
}

func metaEntry(tokens *html.Tokenizer) (string, string) {
	var key, content string
	for {
		name, value, more := tokens.TagAttr()
		switch string(name) {
		case "property", "name":
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(string(value)))
			}
		case "content":
			content = string(value)
		}
		if !more {
			break
		}
	}
	switch key {
	case "og:title", "og:description", "og:site_name", "og:image", "og:image:url",
		"twitter:title", "twitter:description", "twitter:image", "description":
		return key, content
	}
	return "", ""
}

func first(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func tidy(text string, limit int) string {
	var out []rune
	space := true
	for _, r := range text {
		if unicode.IsSpace(r) {
			if !space {
				out = append(out, ' ')
			}
			space = true
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		out = append(out, r)
		space = false
	}
	if n := len(out); n > 0 && out[n-1] == ' ' {
		out = out[:n-1]
	}
	if len(out) > limit {
		out = append(out[:limit-1], '…')
	}
	return string(out)
}

func imageOf(raw string, base *url.URL) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u, err := Parse(base.ResolveReference(ref).String())
	if err != nil {
		return ""
	}
	return u.String()
}
