package main

import (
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

// failReasons is every fail(…) argument in the package's non-test Go files. A call
// whose argument is not a string literal is reported as "<not a literal>".
func failReasons(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "fail" {
				return true
			}
			reason := "<not a literal>"
			if len(call.Args) == 1 {
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil {
						reason = s
					}
				}
			}
			if reason == "<not a literal>" {
				t.Errorf("%s: fail() takes one string literal", fset.Position(call.Pos()))
			}
			out = append(out, reason)
			return true
		})
	}
	return out
}

// Every reason the send code can stop with must be on the list the reply window may
// show (runSend turns anything off the list into "send failed"), and every listed
// reason must be one the code can return.
func TestEverySendFailureIsShown(t *testing.T) {
	reasons := failReasons(t)
	if len(reasons) == 0 {
		t.Fatal("no fail(…) calls found")
	}
	for _, r := range reasons {
		if !slices.Contains(sendErrors, r) {
			t.Errorf("the send code fails with %q, which sendErrors does not list", r)
		}
	}
	for _, e := range sendErrors {
		if !slices.Contains(reasons, e) {
			t.Errorf("sendErrors lists %q, which no fail(…) returns", e)
		}
	}
}

// Every reason the reply window can show must be explained in both README error tables.
func TestEverySendFailureIsDocumented(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	en, ko, ok := strings.Cut(string(b), "\n# 한국어")
	if !ok {
		t.Fatal("README has no Korean section")
	}
	var rows []string
	for _, e := range append([]string{errChatNotLoaded.Error(), errSendFailed.Error(), errNoDiskAccess.Error()}, sendErrors...) {
		rows = append(rows, "`not sent: "+e+"`")
	}
	// what the window shows instead of the messages
	rows = append(rows, "| `"+errNoMessages.Error()+"` |", "| `"+errNoDiskAccess.Error()+"` |")
	for _, row := range rows {
		if !strings.Contains(en, row) {
			t.Errorf("English README lacks %s", row)
		}
		if !strings.Contains(ko, row) {
			t.Errorf("Korean README lacks %s", row)
		}
	}
}
