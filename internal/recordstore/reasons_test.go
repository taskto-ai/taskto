package recordstore

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func reasons(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				if id, ok := v.Type.(*ast.Ident); !ok || id.Name != "Reason" {
					continue
				}
				for _, value := range v.Values {
					if lit, ok := value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, _ := strconv.Unquote(lit.Value)
						out = append(out, s)
					}
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestEveryReasonHasItsOwnTranslatedMessage(t *testing.T) {
	all := reasons(t)
	if len(all) < 20 {
		t.Fatalf("found only %v", all)
	}
	for _, tag := range []string{"en", "pt-BR"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "i18n", "locales", tag, "errors.json"))
		if err != nil {
			t.Fatal(err)
		}
		var locale struct {
			Errors map[string]json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(raw, &locale); err != nil {
			t.Fatal(err)
		}
		var messages map[string]string
		if err := json.Unmarshal(locale.Errors["record_invalid_reason"], &messages); err != nil {
			t.Fatalf("%s: errors.record_invalid_reason: %v", tag, err)
		}
		for _, reason := range all {
			if strings.TrimSpace(messages[reason]) == "" {
				t.Errorf("%s: errors.record_invalid_reason.%s has no message", tag, reason)
			}
		}
		for key := range messages {
			if !slices.Contains(all, key) {
				t.Errorf("%s: errors.record_invalid_reason.%s is no reason the store sends", tag, key)
			}
		}
	}
}
