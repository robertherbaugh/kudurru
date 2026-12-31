// Package boundary holds the import rules between the parts of this repository: what
// answers DNS queries needs no license and no ee/ package, and the agent and the server
// share only the protocol (ee/README.md, dev-docs/device-agent.md 10.3 and 11.1). It has
// tests only. They ask `go list`, so a cached result can be older than the code: run
// them with -count=1.
package boundary

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/robertherbaugh/kudurru/"

// queryPath is everything that a DNS query passes through, and what it stands on.
var queryPath = []string{
	"./internal/dnsserver/...", "./internal/pipeline/...", "./internal/stages/...",
	"./internal/upstream/...", "./internal/recursor/...", "./internal/cache/...",
	"./internal/policy/...", "./internal/blocking/...", "./internal/clientid/...",
	"./internal/serving/...", "./internal/servingdns/...", "./internal/servingbuild/...",
	"./internal/store/...",
}

// devicePath is what an enrolled device needs to resolve names and what stores it. A
// device keeps working without a license, so nothing here may ask for one.
var devicePath = []string{
	"./internal/devicecred/...", "./internal/deviceproto/...", "./internal/devicegate/...",
	"./internal/devicetls/...", "./internal/devicestatus/...", "./api/devicekinds/...",
}

type pkg struct {
	path, module string
	standard     bool
	imports      []string
}

// list runs go list in the root of the module. deps adds all dependencies of the
// patterns. Imports of tests are never included.
func list(t *testing.T, goos string, deps bool, patterns ...string) []pkg {
	t.Helper()
	args := []string{"list", "-f", `{{.ImportPath}}|{{.Standard}}|{{with .Module}}{{.Path}}{{end}}|{{join .Imports " "}}`}
	if deps {
		args = append(args, "-deps")
	}
	cmd := exec.Command("go", append(args, patterns...)...) //nolint:gosec // G204: patterns of this file
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if goos != "" {
		cmd.Env = append(cmd.Env, "GOOS="+goos)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(cmd.Args[1:], " "), err, stderr.String())
	}
	var pkgs []pkg
	for line := range strings.Lines(string(out)) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "|", 4)
		if len(f) != 4 {
			t.Fatalf("unexpected line of go list: %q", line)
		}
		pkgs = append(pkgs, pkg{path: f[0], standard: f[1] == "true", module: f[2], imports: strings.Fields(f[3])})
	}
	if len(pkgs) == 0 {
		t.Fatalf("no package matches %v", patterns)
	}
	return pkgs
}

// local returns the path inside this module.
func local(path string) (string, bool) { return strings.CutPrefix(path, module) }

func TestQueryPathImportsNoEE(t *testing.T) {
	for _, pattern := range slices.Concat(queryPath, devicePath) {
		for _, p := range list(t, "", true, pattern) {
			if rel, ok := local(p.path); ok && strings.HasPrefix(rel, "ee/") {
				t.Errorf("%s depends on %s", pattern, rel)
			}
		}
	}
}

func TestDevicePathImportsNoLicense(t *testing.T) {
	for _, pattern := range slices.Concat(queryPath, devicePath) {
		for _, p := range list(t, "", true, pattern) {
			if rel, _ := local(p.path); rel == "internal/license" || strings.HasPrefix(rel, "internal/license/") {
				t.Errorf("%s depends on %s", pattern, rel)
			}
		}
	}
	// The agent carries the two packages that it shares with the server; they stay free
	// of everything else.
	for _, shared := range []string{"internal/devicecred", "internal/deviceproto"} {
		for _, p := range list(t, "", true, "./"+shared) {
			if !p.standard && p.path != module+shared {
				t.Errorf("%s depends on %s", shared, p.path)
			}
		}
	}
}

// A package outside ee/ imports ee/ only where a feature is wired or gated
// (ee/README.md). A new line here needs that reason.
func TestEEImportersAreReviewed(t *testing.T) {
	reviewed := []string{"cmd/kudurru", "internal/api", "internal/auth/stack", "internal/health", "internal/integrationconformance"}
	var found []string
	for _, p := range list(t, "", false, "./...") {
		rel, _ := local(p.path)
		if strings.HasPrefix(rel, "ee/") {
			continue
		}
		if slices.ContainsFunc(p.imports, func(i string) bool { return strings.HasPrefix(i, module+"ee/") }) {
			found = append(found, rel)
		}
	}
	slices.Sort(found)
	if !slices.Equal(found, reviewed) {
		t.Errorf("packages that import ee/: %v, reviewed: %v", found, reviewed)
	}
}

// agentModules are the modules that the agent may link, with their licenses. NOTICE
// names each of them; none may be GPL or EUPL.
var agentModules = map[string]string{
	"fyne.io/systray":               "Apache-2.0",
	"github.com/ebitengine/purego":  "Apache-2.0",
	"github.com/Microsoft/go-winio": "MIT",
	"github.com/godbus/dbus/v5":     "BSD-2-Clause",
	"github.com/miekg/dns":          "BSD-3-Clause",
	"github.com/tailscale/wf":       "BSD-3-Clause",
	"go4.org/netipx":                "BSD-3-Clause",
	"golang.org/x/net":              "BSD-3-Clause",
	"golang.org/x/sys":              "BSD-3-Clause",
}

func TestAgentImportsAllowlist(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			for _, p := range list(t, goos, true, "./ee/agent/...") {
				if p.standard {
					continue
				}
				if err := agentMayImport(p); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func agentMayImport(p pkg) error {
	rel, own := local(p.path)
	switch {
	case !own:
		if agentModules[p.module] == "" {
			return fmt.Errorf("the agent depends on %s of the module %s, which is not reviewed", p.path, p.module)
		}
	case rel == "ee/agent" || strings.HasPrefix(rel, "ee/agent/"):
	case rel == "internal/devicecred" || rel == "internal/deviceproto" || rel == "internal/version":
	default:
		return fmt.Errorf("the agent depends on %s of the server", rel)
	}
	return nil
}

// The jobs of agent.yml run when the filter "agent" of hack/ci-changes.sh matches a
// changed file, so it has to know the folder of every package in the agent.
func TestAgentFilterCoversImports(t *testing.T) {
	script, err := os.ReadFile("../../hack/ci-changes.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^agent='(.+)'$`).FindSubmatch(script)
	if m == nil {
		t.Fatal("hack/ci-changes.sh has no filter agent='...'")
	}
	filter, err := regexp.Compile(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"go.mod", "go.sum", "Makefile", ".goreleaser.yaml", ".github/workflows/agent.yml", ".github/workflows/agent-installers.yml", "hack/agent-linux-e2e.sh", "ee/agent/packaging/linux/restore-dns.sh"}
	for _, goos := range []string{"linux", "windows", "darwin"} {
		for _, p := range list(t, goos, true, "./ee/agent/...") {
			if rel, ok := local(p.path); ok {
				files = append(files, rel+"/x.go")
			}
		}
	}
	for _, f := range files {
		if !filter.MatchString(f) {
			t.Errorf("the filter agent of hack/ci-changes.sh does not match %s", f)
		}
	}
	for _, f := range []string{"internal/dnsserver/server.go", "dashboard/package.json", "docs/README.md", "ee/devices/tokens.go", "internal/versions/x.go"} {
		if filter.MatchString(f) {
			t.Errorf("the filter agent of hack/ci-changes.sh matches %s", f)
		}
	}
}

func TestServerDoesNotImportAgent(t *testing.T) {
	for _, p := range list(t, "", false, "./...") {
		if rel, _ := local(p.path); strings.HasPrefix(rel+"/", "ee/agent/") {
			continue
		}
		for _, i := range p.imports {
			if rel, ok := local(i); ok && strings.HasPrefix(rel+"/", "ee/agent/") {
				t.Errorf("%s imports %s", p.path, rel)
			}
		}
	}
}
