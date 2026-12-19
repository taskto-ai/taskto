package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestEveryServiceThatPicksAModelIsGivenTheAgentPolicyAtStart(t *testing.T) {
	picks := map[string]bool{"conversations": true, "cliaccounts": true, "routines": true, "apps": true}
	wantGiven(t, picks, "SetPolicy", "the agent policy: it would refuse every model it is asked about")
}

func TestEveryServiceThatSpendsTokensIsGivenTheMonthlyCapsAtStart(t *testing.T) {
	spends := map[string]bool{"conversations": true, "cliaccounts": true}
	wantGiven(t, spends, "SetBudgets", "the monthly spending caps: its turns would never be refused over a cap")
}

func wantGiven(t *testing.T, picks map[string]bool, method, what string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]string{}
	given := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			name, ok := n.Lhs[0].(*ast.Ident)
			if !ok || len(n.Rhs) != 1 {
				return true
			}
			if starts(n.Rhs[0], "startCLIWorkers") {
				built[name.Name] = "cliaccounts"
				return true
			}
			if len(n.Lhs) != 1 {
				return true
			}
			if pkg := constructedFrom(n.Rhs[0]); picks[pkg] {
				built[name.Name] = pkg
			}
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != method {
				return true
			}
			if recv, ok := sel.X.(*ast.Ident); ok {
				given[recv.Name] = true
			}
		}
		return true
	})
	if len(built) < len(picks) {
		t.Fatalf("found %v built in main.go, want one of each of %v", built, picks)
	}
	for name, pkg := range built {
		if !given[name] {
			t.Errorf("%s (%s.New) is never given %s", name, pkg, what)
		}
	}
}

func constructedFrom(e ast.Expr) string {
	for {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return ""
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		if pkg, ok := sel.X.(*ast.Ident); ok {
			if sel.Sel.Name == "New" {
				return pkg.Name
			}
			return ""
		}
		e = sel.X
	}
}

func starts(e ast.Expr, function string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	name, ok := call.Fun.(*ast.Ident)
	return ok && name.Name == function
}
