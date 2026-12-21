package starterpacks

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestThePackageMakesNoOutboundCall(t *testing.T) {
	forbidden := []string{"net/smtp", "taskto.ai/taskto/internal/egress", "taskto.ai/taskto/internal/mail", "taskto.ai/taskto/internal/notifications"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		httpName := ""
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if slices.Contains(forbidden, p) {
				t.Errorf("%s imports %s: a starter pack sends nothing out", e.Name(), p)
			}
			if p == "net/http" {
				httpName = "http"
				if imp.Name != nil {
					httpName = imp.Name.Name
				}
			}
		}
		if httpName == "" {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == httpName && !strings.HasPrefix(sel.Sel.Name, "Status") {
				t.Errorf("%s uses http.%s: net/http is imported for status codes only", e.Name(), sel.Sel.Name)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no source files found")
	}
}
