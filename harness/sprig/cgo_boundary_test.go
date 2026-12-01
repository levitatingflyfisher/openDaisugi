package sprig

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSprigZeroCGoBoundary enforces P1-5 mechanically: harness/sprig and its
// in-process pando linkage must stay pure Go with zero cgo, go-sqlite3, Z3, or
// tree-sitter imports.
func TestSprigZeroCGoBoundary(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		`"C"`,
		"mattn/go-sqlite3",
		"tree-sitter",
		"internal/z3",
		"internal/warden",
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, imp := range f.Imports {
			p := imp.Path.Value
			for _, bad := range forbidden {
				if strings.Contains(p, bad) {
					t.Errorf("%s imports forbidden cgo/verifier dependency %s", e.Name(), p)
				}
			}
		}
	}
}
