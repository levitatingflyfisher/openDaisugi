package allotment

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports is every import of this package that is not in the
// standard library, with the reason it is safe. Coppice links this
// package, and coppice must build without daisugi's native libraries,
// so nothing here may import cgo or a package that needs Z3,
// tree-sitter or ONNX. Add a line only after checking that with
// `CGO_ENABLED=0 go build ./allotment/`.
var allowedImports = map[string]string{}

// TestThePackageHasNoCgoImport reads the imports of every file that is
// not a test. It refuses "C", and any package outside the standard
// library that is not in allowedImports.
func TestThePackageHasNoCgoImport(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if path == "C" {
				t.Errorf("%s imports C: this package must hold no cgo", file)
				continue
			}
			first, _, _ := strings.Cut(path, "/")
			if !strings.Contains(first, ".") && first != "daisugi-verify" {
				continue // the standard library
			}
			if _, ok := allowedImports[path]; !ok {
				t.Errorf("%s imports %s, which is not in allowedImports", file, path)
			}
		}
	}
	if checked < 10 {
		t.Fatalf("only %d files were checked; the test is looking in the wrong place", checked)
	}
}
