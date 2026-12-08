package doctext

import (
	"encoding/xml"
	"path"
	"strings"
)

func (a *archive) has(name string) bool {
	_, ok := a.files[name]
	return ok
}

func relAttr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local && a.Name.Space != "" && a.Name.Space != "xmlns" {
			return a.Value
		}
	}
	return ""
}

const maxRelationships = 8192

type relationship struct{ target, kind string }

func (a *archive) relationships(name string) (map[string]relationship, error) {
	rels := map[string]relationship{}
	if !a.has(name) {
		return rels, nil
	}
	dir := path.Dir(path.Dir(name))
	err := a.walk(name, func(_ *walker, t xml.Token) (bool, error) {
		if se, ok := t.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			target := attr(se, "Target")
			if attr(se, "TargetMode") == "External" || target == "" || len(rels) >= maxRelationships {
				return true, nil
			}
			if strings.HasPrefix(target, "/") {
				target = path.Clean(target[1:])
			} else {
				target = path.Join(dir, target)
			}
			rels[attr(se, "Id")] = relationship{target: target, kind: attr(se, "Type")}
		}
		return true, nil
	})
	return rels, err
}

func (a *archive) names(prefix, suffix string) []string {
	var out []string
	for n := range a.files {
		if strings.HasPrefix(n, prefix) && strings.HasSuffix(n, suffix) {
			out = append(out, n)
		}
	}
	return out
}

func attr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local && a.Name.Space != "xmlns" {
			return a.Value
		}
	}
	return ""
}
