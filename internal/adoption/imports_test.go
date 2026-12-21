package adoption

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePath = "taskto.ai/taskto/"

func TestTheReportMakesNoOutboundCallThroughAnythingItImports(t *testing.T) {
	forbidden := []string{"net/smtp", "net/http", modulePath + "internal/egress", modulePath + "internal/mail", modulePath + "internal/notifications"}
	seen := map[string]bool{}
	var walk func(path, dir string)
	walk = func(path, dir string) {
		if seen[path] {
			return
		}
		seen[path] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range file.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if slices.Contains(forbidden, p) {
					t.Errorf("%s imports %s: the adoption report sends nothing out", path, p)
				}
				if rest, ok := strings.CutPrefix(p, modulePath); ok {
					walk(p, filepath.Join("..", "..", filepath.FromSlash(rest)))
				}
			}
		}
	}
	walk(modulePath+"internal/adoption", ".")
}
