package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"daisugi-verify/internal/warden"
)

// cliPaths walks this package's own source and returns every command path
// the binary dispatches: each case of the root switch, and each word its
// handler dispatches on (a switch or == on args[0], sub or verb, or the
// keys of a map the handler indexes with one of them). daisugi pando's
// verbs are the keys of the arity map in pando/cli.go. A handler that
// dispatches no word is a leaf.
func cliPaths(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string]*ast.FuncDecl{}
	var root *ast.SwitchStmt
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			funcs[fd.Name.Name] = fd
			if fd.Name.Name == "run" && fd.Recv != nil {
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if s, ok := n.(*ast.SwitchStmt); ok && root == nil && isArg0(s.Tag) && hasCase(s, "warden") {
						root = s
					}
					return true
				})
			}
		}
	}
	if root == nil {
		t.Fatal("the root dispatch switch was not found")
	}
	var out []string
	for _, st := range root.Body.List {
		cc := st.(*ast.CaseClause)
		for _, e := range cc.List {
			name := strLit(e)
			if name == "" {
				continue
			}
			out = append(out, name)
			handler := calledMethod(cc.Body)
			var subs []string
			if name == "pando" {
				subs = pandoVerbs(t)
			} else if fd := funcs[handler]; fd != nil {
				subs = dispatchWords(fd)
			}
			for _, s := range subs {
				out = append(out, name+" "+s)
			}
		}
	}
	// The warden check entry and the fence are dispatched before the switch.
	out = append(out, "warden check", "fence")
	for _, n := range notInBinary {
		out = append(out, n)
	}
	sort.Strings(out)
	uniq := out[:0]
	for i, p := range out {
		if i == 0 || p != out[i-1] {
			uniq = append(uniq, p)
		}
	}
	return uniq
}

func strLit(e ast.Expr) string {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return ""
	}
	s, err := strconv.Unquote(b.Value)
	if err != nil {
		return ""
	}
	return s
}

func isArg0(e ast.Expr) bool {
	ix, ok := e.(*ast.IndexExpr)
	if !ok {
		return false
	}
	id, ok := ix.X.(*ast.Ident)
	return ok && id.Name == "args" && strLit(ix.Index) == "" && isZero(ix.Index)
}

func isZero(e ast.Expr) bool {
	b, ok := e.(*ast.BasicLit)
	return ok && b.Kind == token.INT && b.Value == "0"
}

// isDispatchVar is args[0], or a variable named sub or verb.
func isDispatchVar(e ast.Expr) bool {
	if isArg0(e) {
		return true
	}
	id, ok := e.(*ast.Ident)
	return ok && (id.Name == "sub" || id.Name == "verb")
}

func hasCase(s *ast.SwitchStmt, word string) bool {
	for _, st := range s.Body.List {
		for _, e := range st.(*ast.CaseClause).List {
			if strLit(e) == word {
				return true
			}
		}
	}
	return false
}

func calledMethod(body []ast.Stmt) string {
	for _, st := range body {
		r, ok := st.(*ast.ReturnStmt)
		if !ok || len(r.Results) != 1 {
			continue
		}
		c, ok := r.Results[0].(*ast.CallExpr)
		if !ok {
			continue
		}
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
			return sel.Sel.Name
		}
	}
	return ""
}

// dispatchWords is every word a handler dispatches on, help and options
// left out.
func dispatchWords(fd *ast.FuncDecl) []string {
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !strings.HasPrefix(s, "-") && s != "help" {
			seen[s] = true
		}
	}
	maps := map[string]*ast.CompositeLit{}
	indexed := map[string]bool{}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SwitchStmt:
			if x.Tag != nil && isDispatchVar(x.Tag) {
				for _, st := range x.Body.List {
					for _, e := range st.(*ast.CaseClause).List {
						add(strLit(e))
					}
				}
			}
		case *ast.BinaryExpr:
			if x.Op == token.EQL {
				if isDispatchVar(x.X) {
					add(strLit(x.Y))
				} else if isDispatchVar(x.Y) {
					add(strLit(x.X))
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == 1 && len(x.Rhs) == 1 {
				if id, ok := x.Lhs[0].(*ast.Ident); ok {
					if cl, ok := x.Rhs[0].(*ast.CompositeLit); ok {
						if _, ok := cl.Type.(*ast.MapType); ok {
							maps[id.Name] = cl
						}
					}
				}
			}
		case *ast.IndexExpr:
			if id, ok := x.X.(*ast.Ident); ok && isDispatchVar(x.Index) {
				indexed[id.Name] = true
			}
		}
		return true
	})
	for name, cl := range maps {
		if !indexed[name] {
			continue
		}
		for _, e := range cl.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				add(strLit(kv.Key))
			}
		}
	}
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// pandoVerbs is the keys of the arity map in pando.Run.
func pandoVerbs(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filepath.Join("..", "..", "pando", "cli.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(af, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 1 {
			return true
		}
		if id, ok := a.Lhs[0].(*ast.Ident); !ok || id.Name != "arity" {
			return true
		}
		for _, e := range a.Rhs[0].(*ast.CompositeLit).Elts {
			out = append(out, strLit(e.(*ast.KeyValueExpr).Key))
		}
		return false
	})
	if len(out) == 0 {
		t.Fatal("pando's arity map was not found")
	}
	sort.Strings(out)
	return out
}

func tablePaths() map[string]bool {
	out := map[string]bool{}
	for name, e := range warden.DaisugiVerbs().Commands {
		out[name] = true
		for sub := range e.Subs {
			out[name+" "+sub] = true
		}
	}
	return out
}

// helpAllPaths is every path the oracle's help --all lists (helpall_gen.go).
func helpAllPaths() map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(helpAll, "\n") {
		if !strings.HasPrefix(line, "  ") {
			continue
		}
		f := strings.Fields(line)
		if strings.HasPrefix(line, "    ") && len(f) >= 2 {
			out[f[0]+" "+f[1]] = true
		} else if len(f) >= 1 {
			out[f[0]] = true
		}
	}
	return out
}

// Every command and subcommand the Go binary dispatches has a read or
// write mark in the command table the warden reads.
func TestEveryGoSubcommandHasAMark(t *testing.T) {
	marked := tablePaths()
	paths := cliPaths(t)
	if len(paths) < 150 {
		t.Fatalf("the walk found only %d paths: the dispatch changed shape", len(paths))
	}
	for _, p := range paths {
		if !marked[p] {
			t.Errorf("%q has no mark in daisugi-verbs.json", p)
		}
	}
}

// Every mark names a command one of the CLIs carries: the Go binary's
// dispatch, or the oracle's help --all.
func TestEveryMarkNamesACommand(t *testing.T) {
	known := helpAllPaths()
	for _, p := range cliPaths(t) {
		known[p] = true
	}
	for p := range tablePaths() {
		if !known[p] {
			t.Errorf("%q is marked but no CLI carries it", p)
		}
	}
}

// A help flag makes any use a read (daisugi_verbs): every command path,
// with --help or -h, writes nothing to an empty home and returns.
func TestHelpWritesNothing(t *testing.T) {
	var paths []string
	for p := range tablePaths() {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) < 150 {
		t.Fatalf("only %d paths", len(paths))
	}
	for _, p := range paths {
		for _, flag := range warden.DaisugiVerbs().Help {
			home := t.TempDir()
			args := append(strings.Fields(p), flag)
			done := make(chan int, 1)
			go func() {
				code, _, _ := run(t, home, "", args...)
				done <- code
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Errorf("%v did not return", args)
				continue
			}
			var wrote []string
			filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
				if path != home {
					wrote = append(wrote, path)
				}
				return nil
			})
			if len(wrote) > 0 {
				t.Errorf("%v wrote %v", args, wrote)
			}
		}
	}
}
