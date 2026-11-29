package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// The handler-level HTTP test checks the internal path and authentication.
// This check ties that route to the root router used by the product.
func TestMainCallsRegisterFillStreamInternalOnRootAppBeforeAPIGroup(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var mainFn *ast.FuncDecl
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "main" {
			mainFn = fn
		}
	}
	if mainFn == nil {
		t.Fatal("main not found")
	}
	var wiredAt, apiGroupAt token.Pos
	ast.Inspect(mainFn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch fun.Sel.Name {
		case "RegisterFillStreamInternal":
			if len(call.Args) == 2 {
				if root, ok := call.Args[0].(*ast.Ident); ok && root.Name == "app" {
					wiredAt = call.Pos()
				}
			}
		case "Group":
			if len(call.Args) > 0 {
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `"/api"` && apiGroupAt == 0 {
					apiGroupAt = call.Pos()
				}
			}
		}
		return true
	})
	if wiredAt == 0 {
		t.Fatal("main() must call handlers.RegisterFillStreamInternal(app, deps) on the root app")
	}
	if apiGroupAt == 0 || wiredAt > apiGroupAt {
		t.Fatalf("handlers.RegisterFillStreamInternal must be wired before app.Group(\"/api\") (wired=%d api=%d)", wiredAt, apiGroupAt)
	}
}
