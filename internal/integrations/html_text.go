package integrations

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func htmlText(data []byte) (string, bool) {
	root, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", false
	}
	var out strings.Builder
	writeHTMLText(&out, root)
	lines := strings.Split(out.String(), "\n")
	kept := lines[:0]
	blank := true
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" && blank {
			continue
		}
		blank = line == ""
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), true
}

func writeHTMLText(out *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		out.WriteString(strings.NewReplacer("\r", " ", "\n", " ").Replace(n.Data))
		return
	case html.ElementNode:
		if hiddenElement(n) {
			return
		}
	}
	block := n.Type == html.ElementNode && blockElement(n.DataAtom)
	if block {
		out.WriteByte('\n')
	}
	if n.DataAtom == atom.Li {
		out.WriteString("- ")
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		writeHTMLText(out, child)
	}
	if n.DataAtom == atom.Td || n.DataAtom == atom.Th {
		out.WriteByte(' ')
	}
	if block {
		out.WriteByte('\n')
	}
}

func hiddenElement(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Head, atom.Title, atom.Template, atom.Noscript, atom.Svg, atom.Math, atom.Object, atom.Iframe, atom.Embed, atom.Select, atom.Textarea:
		return true
	}
	for _, attr := range n.Attr {
		switch strings.ToLower(attr.Key) {
		case "hidden":
			return true
		case "style":
			style := strings.ToLower(strings.Join(strings.Fields(attr.Val), ""))
			for _, mark := range []string{"display:none", "visibility:hidden", "font-size:0", "opacity:0;", "mso-hide:all"} {
				if strings.Contains(style+";", mark) && !strings.Contains(style, "font-size:0.") {
					return true
				}
			}
		}
	}
	return false
}

func blockElement(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Br, atom.Hr, atom.Tr, atom.Table, atom.Ul, atom.Ol, atom.Li, atom.Blockquote, atom.Pre,
		atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Address, atom.Dl, atom.Dt, atom.Dd:
		return true
	}
	return false
}
