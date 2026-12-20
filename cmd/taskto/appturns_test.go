package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestAnAppsAgentTurnIsStartedWithNoTools(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "appturns.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	starts := 0
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if sel, ok := lit.Type.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Start" {
			return true
		}
		starts++
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Tools" {
				if value, ok := kv.Value.(*ast.Ident); !ok || value.Name != "false" {
					t.Errorf("an app's agent turn is started with tools: %v", kv.Value)
				}
			}
		}
		return true
	})
	if starts != 1 {
		t.Fatalf("found %d conversation starts in appturns.go, want 1", starts)
	}
}
