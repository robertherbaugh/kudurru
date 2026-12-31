package desktop

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestSource reads the parts of the agent that this machine cannot run and holds what a
// reviewer would have to look for (dev-docs/device-agent.md 11.10, rules 4 and 8): a DLL
// comes from the system folder only, a program is a constant with an absolute path, and the
// environment has no say.
func TestSource(t *testing.T) {
	const tray = "../../cmd/kudurru-agent-tray/"
	starts := map[string][]string{ // who may start programs, and how
		"../osdarwin/run_darwin.go": {"exec.CommandContext(ctx, program, args)"},
		tray + "tray_linux.go":      {"exec.Command(opener, address)"},
		tray + "tray_darwin.go":     {"exec.Command(opener, address)", `exec.Command(osascript, "-e", enrollment)`},
	}
	var paths []string
	for _, pattern := range []string{"*.go", "../oswin/*.go", "../osdarwin/*.go", tray + "*.go", "../../ipc/*_windows.go", "../../store/*_windows.go", "../../cmd/kudurru-agent/*_windows.go"} {
		found, err := filepath.Glob(pattern)
		if err != nil || len(found) == 0 {
			t.Fatalf("%s: %v", pattern, err)
		}
		for _, f := range found {
			paths = append(paths, filepath.ToSlash(f))
		}
	}
	dlls, macs := 0, 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range file.Imports {
			if name, _ := strconv.Unquote(i.Path.Value); name == "plugin" || name == "C" || (name == "os/exec" && starts[path] == nil) {
				t.Errorf("%s imports %s", path, name)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok {
				switch s.Sel.Name {
				case "LoadDLL", "MustLoadDLL", "NewLazyDLL", "LoadLibrary", "LoadLibraryEx", "StartProcess", "CreateProcess", "CreateProcessAsUser", "Getenv", "LookupEnv", "Environ", "ExpandEnv", "LookPath":
					t.Errorf("%s uses %s", set.Position(n.Pos()), s.Sel.Name)
				case "ShellExecute":
					if path != tray+"tray_windows.go" {
						t.Errorf("%s uses %s", set.Position(n.Pos()), s.Sel.Name)
					}
				}
				return true
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var args []string
			for _, a := range call.Args {
				switch a := a.(type) {
				case *ast.Ident:
					args = append(args, a.Name)
				case *ast.BasicLit:
					args = append(args, a.Value)
				default:
					args = append(args, "?")
				}
			}
			switch name := called(call); {
			case strings.HasPrefix(name, "exec."):
				if got := name + "(" + strings.Join(args, ", ") + ")"; !slices.Contains(starts[path], got) {
					t.Errorf("%s: %s", set.Position(n.Pos()), got)
				}
			case strings.HasSuffix(name, "NewLazySystemDLL"):
				dlls++
				l, ok := call.Args[0].(*ast.BasicLit)
				if !ok || strings.ContainsAny(l.Value, `/\`) {
					t.Errorf("%s: the DLL is no plain name", set.Position(n.Pos()))
				}
			case strings.HasPrefix(path, "../osdarwin/") && (name == "run" || strings.HasSuffix(name, ".run")):
				macs++
				if len(args) < 2 || (!slices.Contains(programsOfMac(t), args[1]) && args[1] != "program") {
					t.Errorf("%s starts %q", set.Position(n.Pos()), args)
				}
			}
			return true
		})
	}
	if dlls < 5 || macs < 10 {
		t.Errorf("%d DLLs and %d programs of a Mac were seen", dlls, macs)
	}
}

func called(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if x, ok := f.X.(*ast.Ident); ok {
			return x.Name + "." + f.Sel.Name
		}
		return "." + f.Sel.Name
	}
	return ""
}

// programsOfMac are the constants of programs.go, each an absolute path of the system.
func programsOfMac(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../osdarwin/programs.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range file.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			for i, name := range v.Names {
				if i >= len(v.Values) {
					continue
				}
				l, ok := v.Values[i].(*ast.BasicLit)
				if !ok {
					continue
				}
				path, _ := strconv.Unquote(l.Value)
				for _, folder := range []string{"/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/"} {
					if strings.HasPrefix(path, folder) {
						out = append(out, name.Name)
					}
				}
			}
		}
	}
	return out
}
