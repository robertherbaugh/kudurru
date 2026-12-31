package engine_test

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type source struct {
	path string
	file *ast.File
}

// sources parses the files of a folder that belong to the program.
func sources(t *testing.T, dir string) (*token.FileSet, []source) {
	t.Helper()
	set, out := token.NewFileSet(), []source(nil)
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(set, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, source{path, f})
	}
	if len(out) == 0 {
		t.Fatalf("no source in %s", dir)
	}
	return set, out
}

// TestNoSystem: the core and the stub are the same on every system. They start no process
// and make no system call, so nothing that a server or a network says can become one
// (dev-docs/device-agent.md 11.1 and 11.10, rules 4 and 8).
func TestNoSystem(t *testing.T) {
	for _, dir := range []string{".", "../stub"} {
		_, files := sources(t, dir)
		for _, s := range files {
			for _, i := range s.file.Imports {
				path, err := strconv.Unquote(i.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if slices.Contains([]string{"os", "os/exec", "os/signal", "os/user", "syscall", "unsafe", "plugin"}, path) || strings.HasPrefix(path, "golang.org/x/sys") {
					t.Errorf("%s imports %s", s.path, path)
				}
			}
			for _, g := range s.file.Comments {
				for _, c := range g.List {
					if constraint.IsGoBuild(c.Text) || constraint.IsPlusBuild(c.Text) {
						t.Errorf("%s has a build tag", s.path)
					}
				}
			}
			for _, system := range []string{"linux", "windows", "darwin", "unix"} {
				if strings.HasSuffix(s.path, "_"+system+".go") {
					t.Errorf("%s is for one system only", s.path)
				}
			}
		}
	}
}

// TestProgramsOfTheSystem: outside the adapters for Windows and macOS, a program
// is started by a fixed absolute path and with an empty environment (11.10, rule 4).
func TestProgramsOfTheSystem(t *testing.T) {
	for _, dir := range []string{"../store", "../ipc", "../cli", "../cmd/kudurru-agent", "../platform/oslinux"} {
		set, files := sources(t, dir)
		fixed := map[string]string{} // the constants of the package
		for _, s := range files {
			ast.Inspect(s.file, func(n ast.Node) bool {
				d, ok := n.(*ast.GenDecl)
				if !ok || d.Tok != token.CONST {
					return true
				}
				for _, spec := range d.Specs {
					v := spec.(*ast.ValueSpec)
					for i, name := range v.Names {
						if i < len(v.Values) {
							if l, ok := v.Values[i].(*ast.BasicLit); ok {
								fixed[name.Name] = l.Value
							}
						}
					}
				}
				return true
			})
		}
		for _, s := range files {
			for _, decl := range s.file.Decls {
				var starts []*ast.CallExpr
				empty := false
				ast.Inspect(decl, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.CallExpr:
						if f, ok := n.Fun.(*ast.SelectorExpr); ok {
							if x, ok := f.X.(*ast.Ident); ok && x.Name == "exec" {
								starts = append(starts, n)
							}
						}
					case *ast.AssignStmt:
						for i, l := range n.Lhs {
							f, ok := l.(*ast.SelectorExpr)
							if !ok || f.Sel.Name != "Env" || i >= len(n.Rhs) {
								continue
							}
							c, ok := n.Rhs[i].(*ast.CompositeLit)
							empty = ok && len(c.Elts) == 0
						}
					}
					return true
				})
				for _, c := range starts {
					at := set.Position(c.Pos())
					name, program := c.Fun.(*ast.SelectorExpr).Sel.Name, 0
					switch name {
					case "Command":
					case "CommandContext":
						program = 1
					default:
						t.Errorf("%s: exec.%s", at, name)
						continue
					}
					path := ""
					switch p := c.Args[program].(type) {
					case *ast.BasicLit:
						path = p.Value
					case *ast.Ident:
						path = fixed[p.Name]
					}
					if path, _ = strconv.Unquote(path); !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, `C:\Windows\`) {
						t.Errorf("%s starts a program without a fixed absolute path", at)
					}
					if !empty {
						t.Errorf("%s starts a program with the environment of the service", at)
					}
				}
			}
		}
	}
	if _, err := os.Stat("../store/managed_darwin.go"); err != nil {
		t.Fatal(err) // the test looks at the wrong place
	}
}

// TestNoDefaultClient: the clients of net/http and the proxy variables of the environment
// belong to whoever started the process. The agent makes its own clients, and no request
// goes to a proxy (5.1).
func TestNoDefaultClient(t *testing.T) {
	forbidden := []string{"ProxyFromEnvironment", "DefaultTransport", "DefaultClient", "Get", "Head", "Post", "PostForm"}
	for _, dir := range []string{".", "../stub", "../pin", "../store", "../ipc", "../cli", "../cmd/kudurru-agent", "../platform/oslinux"} {
		set, files := sources(t, dir)
		for _, s := range files {
			ast.Inspect(s.file, func(n ast.Node) bool {
				f, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := f.X.(*ast.Ident); ok && x.Name == "http" && slices.Contains(forbidden, f.Sel.Name) {
					t.Errorf("%s: http.%s", set.Position(f.Pos()), f.Sel.Name)
				}
				return true
			})
		}
	}
}
