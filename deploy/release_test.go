package deploy_test

import (
	"bufio"
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	yamlv3 "go.yaml.in/yaml/v3"

	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/testutil/kudurrutest"
)

// TestGoreleaserConfig pins the release contract of .goreleaser.yaml
// (dev-docs/design-record.md §12, D68): CGO_ENABLED=0 binaries for linux and
// darwin on amd64 and arm64, distroless nonroot ko images for linux/amd64
// and linux/arm64 plus a -debug variant, deb/rpm/apk with the systemd unit,
// cosign signatures. For the agent (dev-docs/device-agent.md 15.1): its programs
// for every system, a zip for Windows, deb and rpm with the unit and the script
// that restores the DNS settings. `goreleaser check` in CI validates the schema.
func TestGoreleaserConfig(t *testing.T) {
	root := repoRoot(t)
	b := readRepoFile(t, ".goreleaser.yaml")
	var cfg map[string]any
	if err := yamlv3.Unmarshal(b, &cfg); err != nil {
		t.Fatalf(".goreleaser.yaml does not parse: %v", err)
	}
	if cfg["version"] != 2 {
		t.Errorf("goreleaser config version = %v, want 2", cfg["version"])
	}
	builds := byID(t, cfg["builds"], "kudurru", "kudurru-agent", "kudurru-agent-tray")
	for id, goos := range map[string][]any{
		"kudurru":            {"linux", "darwin"},
		"kudurru-agent":      {"linux", "darwin", "windows"},
		"kudurru-agent-tray": {"linux", "darwin", "windows"},
	} {
		build := builds[id]
		if !slices.Contains(list(build["env"]), any("CGO_ENABLED=0")) || !slices.Contains(list(build["env"]), any("GOPROXY=off")) {
			t.Errorf("build %s must set CGO_ENABLED=0 and GOPROXY=off", id)
		}
		if !slices.Equal(list(build["goos"]), goos) || !slices.Equal(list(build["goarch"]), []any{"amd64", "arm64"}) {
			t.Errorf("build %s is for %v on %v, want %v on amd64 and arm64", id, build["goos"], build["goarch"], goos)
		}
		if ld := fmt.Sprint(build["ldflags"]); !strings.Contains(ld, "internal/version.Version={{ .Version }}") ||
			strings.Contains(ld, "windowsgui") != (id == "kudurru-agent-tray") {
			t.Errorf("build %s: ldflags %v", id, build["ldflags"])
		}
	}
	tags := map[string]bool{}
	publish := string(readRepoFile(t, ".github/workflows/publish.yml"))
	for _, k := range list(cfg["kos"]) {
		km := mapOf(k)
		// publish.yml passes the kudurru-base digest (images/base); the
		// fallback is the distroless image that base is built on.
		env, fallback, ok := koBase(str(km["base_image"]))
		if !ok {
			t.Errorf("ko %v: base image %v is not {{ envOrDefault \"<VAR>\" \"<distroless>\" }}", km["id"], km["base_image"])
			continue
		}
		if !strings.HasPrefix(fallback, "gcr.io/distroless/static:") || !strings.Contains(fallback, "nonroot") {
			t.Errorf("ko %v: base image %v is not distroless static nonroot", km["id"], fallback)
		}
		if !digestRefRE.MatchString(fallback) {
			t.Errorf("ko %v: base image %v is not pinned as tag@sha256:<digest>", km["id"], fallback)
		}
		if !strings.Contains(publish, "\n          "+env+": ghcr.io/robertherbaugh/kudurru-base@${{ steps.") {
			t.Errorf("ko %v: publish.yml does not set %s to a kudurru-base digest", km["id"], env)
		}
		if !slices.Equal(list(km["platforms"]), []any{"linux/amd64", "linux/arm64"}) {
			t.Errorf("ko %v: platforms %v, want linux/amd64 and linux/arm64 (D68)", km["id"], km["platforms"])
		}
		if !slices.Contains(list(km["env"]), any("CGO_ENABLED=0")) {
			t.Errorf("ko %v must build with CGO_ENABLED=0", km["id"])
		}
		for _, tg := range list(km["tags"]) {
			tags[str(tg)] = true
		}
	}
	if !tags["{{ .Version }}"] || !tags["{{ .Version }}-debug"] {
		t.Errorf("images need the version tag and the -debug variant, got %v", tags)
	}
	// A release candidate publishes <version>-rc.<N> only; the release moves
	// latest (dev-docs/release-checklist.md, "Release pipeline").
	if !tags["{{ if not .Prerelease }}latest{{ end }}"] {
		t.Errorf("images need latest for releases only, got %v", tags)
	}
	for tg := range tags {
		if strings.Contains(tg, "latest") && !strings.Contains(tg, "if not .Prerelease") {
			t.Errorf("image tag %q moves latest on a release candidate", tg)
		}
	}
	// Every binary embeds dashboard/dist: the before hook builds the dashboard.
	if !slices.Contains(list(mapOf(cfg["before"])["hooks"]), any("make dashboard-build")) {
		t.Errorf("before hooks must run make dashboard-build, or the binaries embed the placeholder dashboard")
	}
	if !slices.Contains(list(mapOf(cfg["before"])["hooks"]), any("make release-manifests RELEASE_ARTIFACT_VERSION={{ .Version }}")) {
		t.Error("release artifacts must use the actual GA, RC or snapshot version")
	}
	for _, want := range []string{"go run ./hack/agent-winres -version {{ .Version }}", "hack/agent-licenses.sh " + agentLicenses} {
		if !slices.Contains(list(mapOf(cfg["before"])["hooks"]), any(want)) {
			t.Errorf("before hooks must run %s", want)
		}
	}
	archives := byID(t, cfg["archives"], "kudurru", "kudurru-agent", "compose")
	if ids := list(archives["kudurru"]["ids"]); !slices.Equal(ids, []any{"kudurru"}) {
		t.Errorf("the server's archive has the builds %v", ids)
	}
	files := list(archives["compose"]["files"])
	if len(files) != 1 || dig(files[0], "src") != "bin/release/compose/**/*" {
		t.Error("Compose archive must use staged release files")
	} else if dig(files[0], "dst") != "compose" || dig(files[0], "strip_parent") != false {
		t.Error("Compose archive must preserve nested paths under compose/")
	}
	agent := archives["kudurru-agent"]
	if ids := list(agent["ids"]); !slices.Equal(ids, []any{"kudurru-agent", "kudurru-agent-tray"}) {
		t.Errorf("the agent's archive has the builds %v", ids)
	}
	// "install" on macOS takes the icon from beside itself, so both are in every archive.
	if agent["allow_different_binary_count"] != nil || agent["name_template"] != "kudurru-agent_{{ .Version }}_{{ .Os }}_{{ .Arch }}" {
		t.Errorf("the agent's archive: %v", agent)
	}
	if o := list(agent["format_overrides"]); len(o) != 1 || dig(o[0], "goos") != "windows" || !slices.Equal(list(dig(o[0], "formats")), []any{"zip"}) {
		t.Errorf("the agent's archive for Windows must be a zip, got %v", o)
	}
	for _, f := range agent["files"].([]any) {
		src := str(f)
		if m, ok := f.(map[string]any); ok {
			src = str(m["src"])
		}
		if _, err := os.Stat(filepath.Join(root, src)); src != agentLicenses && err != nil {
			t.Errorf("the agent's archive: %v", err)
		}
	}
	if !strings.Contains(publish, "\n            dist/*.zip\n") {
		t.Error("publish.yml has no build provenance for the zip archives")
	}

	packages := byID(t, cfg["nfpms"], "packages", "kudurru-agent")
	for id, want := range map[string]struct{ builds, formats, files []any }{
		"packages": {
			[]any{"kudurru"}, []any{"deb", "rpm", "apk"},
			[]any{"/usr/lib/systemd/system/kudurru.service"},
		},
		"kudurru-agent": {
			[]any{"kudurru-agent", "kudurru-agent-tray"}, []any{"deb", "rpm"},
			[]any{
				"/usr/lib/systemd/system/kudurru-agent.service", "/usr/lib/kudurru-agent/restore-dns.sh",
				"/usr/lib/udev/rules.d/80-kudurru-agent.rules", "/usr/lib/systemd/network/00-kudurru-agent.network",
				"/etc/xdg/autostart/kudurru-agent-tray.desktop", "/etc/kudurru-agent",
			},
		},
	} {
		nm := packages[id]
		if !slices.Equal(list(nm["ids"]), want.builds) || !slices.Equal(list(nm["formats"]), want.formats) {
			t.Errorf("%s: %v of %v, want %v of %v", id, nm["formats"], nm["ids"], want.formats, want.builds)
		}
		var dst []any
		for _, c := range list(nm["contents"]) {
			dst = append(dst, mapOf(c)["dst"])
			if src := str(mapOf(c)["src"]); src != "" && src != agentLicenses {
				if _, err := os.Stat(filepath.Join(root, src)); err != nil {
					t.Errorf("nfpm content %s: %v", src, err)
				}
			}
		}
		for _, f := range want.files {
			if !slices.Contains(dst, f) {
				t.Errorf("%s must install %s", id, f)
			}
		}
		if len(mapOf(nm["scripts"])) == 0 {
			t.Errorf("%s has no scripts", id)
		}
		for _, s := range mapOf(nm["scripts"]) {
			st, err := os.Stat(filepath.Join(root, str(s)))
			if err != nil {
				t.Errorf("nfpm script %v: %v", s, err)
			} else if st.Mode()&0o111 == 0 {
				t.Errorf("nfpm script %v is not executable", s)
			}
		}
	}
	if len(list(cfg["signs"])) == 0 || len(list(cfg["docker_signs"])) == 0 {
		t.Errorf("releases are cosign-signed (signs and docker_signs)")
	}
}

// agentLicenses is a file that a hook of .goreleaser.yaml makes.
const agentLicenses = "bin/release/agent/THIRD_PARTY_LICENSES.txt"

// byID returns the entries of a goreleaser section, which must have exactly these IDs.
func byID(t *testing.T, section any, want ...string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, e := range list(section) {
		out[str(mapOf(e)["id"])] = mapOf(e)
	}
	if got := slices.Sorted(maps.Keys(out)); !slices.Equal(got, slices.Sorted(slices.Values(want))) || len(got) != len(list(section)) {
		t.Fatalf("entries %v, want %v", got, want)
	}
	return out
}

// TestAgentSigning holds the rules of dev-docs/device-agent.md 15.3: signing happens only
// in the protected environment, which only the release can reach, and only while it is
// enabled; the one job that writes to the release has no access to it.
func TestAgentSigning(t *testing.T) {
	type job struct {
		If          string            `yaml:"if"`
		Environment string            `yaml:"environment"`
		Permissions map[string]string `yaml:"permissions"`
		Uses        string            `yaml:"uses"`
	}
	type workflow struct {
		On          map[string]any    `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]job    `yaml:"jobs"`
	}
	files, err := filepath.Glob(filepath.Join(repoRoot(t), ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		text := readRepoFile(t, ".github/workflows/"+name)
		if !strings.HasPrefix(name, "agent") {
			if strings.Contains(string(text), "agent-signing") {
				t.Errorf("%s names the environment agent-signing", name)
			}
			continue
		}
		if strings.Contains(string(text), "secrets.") {
			t.Errorf("%s uses a secret", name)
		}
		var w workflow
		if err := yamlv3.Unmarshal(text, &w); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(w.Permissions) != 1 || w.Permissions["contents"] != "read" {
			t.Errorf("%s: permissions %v", name, w.Permissions)
		}
		if name != "agent-installers.yml" {
			for id, j := range w.Jobs {
				write := slices.ContainsFunc(slices.Collect(maps.Values(j.Permissions)), func(p string) bool { return p != "read" })
				if j.Environment != "" || write {
					t.Errorf("%s: %s has %q and %v; it runs the code of pull requests", name, id, j.Environment, j.Permissions)
				}
			}
			continue
		}
		if _, ok := w.On["workflow_call"]; !ok || len(w.On) != 1 {
			t.Errorf("%s must start from publish.yml only: %v", name, w.On)
		}
		for id, j := range w.Jobs {
			if (j.Environment != "") != (id == "windows-signed") || (j.Permissions["contents"] == "write") != (id == "publish") {
				t.Errorf("%s: %s has %q and %v", name, id, j.Environment, j.Permissions)
			}
		}
		if s, p := w.Jobs["windows-signed"], w.Jobs["windows-preview"]; s.Environment != "agent-signing" ||
			s.If != "vars.AGENT_SIGNING_ENABLED == 'true'" || p.If != "vars.AGENT_SIGNING_ENABLED != 'true'" {
			t.Errorf("%s: signing runs in %q if %s, the preview if %s", name, s.Environment, s.If, p.If)
		}
	}
}

// TestAgentInstallers runs the gate before the publication of the installers.
func TestAgentInstallers(t *testing.T) {
	const x64, arm64 = "kudurru-agent_1.2.3_windows_x64", "kudurru-agent_1.2.3_windows_arm64"
	for name, c := range map[string]struct {
		files   []string
		enabled string
		ok      bool
	}{
		"a preview":                     {[]string{x64 + "_unsigned.msi", arm64 + "_unsigned.msi"}, "", true},
		"signed":                        {[]string{x64 + ".msi", arm64 + ".msi"}, "true", true},
		"a preview, signing enabled":    {[]string{x64 + "_unsigned.msi", arm64 + "_unsigned.msi"}, "true", false},
		"one unsigned, signing enabled": {[]string{x64 + ".msi", arm64 + "_unsigned.msi"}, "true", false},
		"no mark, signing off":          {[]string{x64 + ".msi", arm64 + ".msi"}, "", false},
		"one is missing":                {[]string{x64 + ".msi"}, "true", false},
		"one too many":                  {[]string{x64 + ".msi", arm64 + ".msi", "kudurru-agent.exe"}, "true", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range c.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), filepath.Join(repoRoot(t), "hack", "agent-installers.sh"), "check", dir) //nolint:gosec // G204: a script of the repository
			cmd.Env = append(os.Environ(), "AGENT_SIGNING_ENABLED="+c.enabled)
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.ok {
				t.Fatalf("%v\n%s", err, out)
			}
			sums, _ := os.ReadFile(filepath.Join(dir, "checksums-installers.txt")) //nolint:gosec // G304: a file of this test
			if n := strings.Count(string(sums), "\n"); c.ok && n != 2 || !c.ok && n != 0 {
				t.Errorf("the list has %d lines:\n%s", n, sums)
			}
		})
	}
}

// TestInstallerNames: the commands of the server and the texts of the dashboard name files
// that a release has. ee/devices.InstallersSigned decides alone.
func TestInstallerNames(t *testing.T) {
	root, signed := repoRoot(t), strconv.FormatBool(devices.InstallersSigned)
	script := func(enabled string, args ...string) error {
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "hack", "agent-installers.sh"), args...) //nolint:gosec // G204: a script of the repository
		cmd.Env = append(os.Environ(), "AGENT_SIGNING_ENABLED="+enabled)
		out, err := cmd.CombinedOutput()
		t.Logf("%v, signing %s: %v\n%s", args, enabled, err, out)
		return err
	}
	if err := script(signed, "names"); err != nil {
		t.Error("the script refuses the constant of the server")
	}
	if err := script(strconv.FormatBool(!devices.InstallersSigned), "names"); err == nil {
		t.Error("the script accepts names of files that do not exist")
	}

	// What check accepts is what the workflow publishes.
	dir := t.TempDir()
	for _, arch := range []string{"x64", "arm64"} {
		if err := os.WriteFile(filepath.Join(dir, devices.WindowsInstaller("v1.2.3", arch)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := script(signed, "check", dir); err != nil {
		t.Error("the server names other files than the workflow publishes")
	}
	if _, err := os.Stat(filepath.Join(dir, devices.WindowsInstaller("1.2.3", "x64"))); err != nil {
		t.Error(err)
	}
	build := string(readRepoFile(t, "ee/agent/packaging/windows/build-msi.sh"))
	if !strings.Contains(build, `out="$dir/kudurru-agent_${version}_windows_$arch$mark.msi"`) {
		t.Error("build-msi.sh gives the installers another name")
	}

	publish, installers := string(readRepoFile(t, ".github/workflows/publish.yml")), string(readRepoFile(t, ".github/workflows/agent-installers.yml"))
	if before, _, ok := strings.Cut(publish, "\n  release:\n"); !ok || !strings.Contains(before, "AGENT_SIGNING_ENABLED: ${{ vars.AGENT_SIGNING_ENABLED }}\n        run: hack/agent-installers.sh names\n") {
		t.Error("publish.yml does not compare the names before it publishes")
	}
	var cfg struct {
		Checksum struct {
			Name string `yaml:"name_template"`
		} `yaml:"checksum"`
	}
	if err := yamlv3.Unmarshal(readRepoFile(t, ".goreleaser.yaml"), &cfg); err != nil {
		t.Fatal(err)
	}
	dashboard := string(readRepoFile(t, "dashboard/src/lib/devices.ts"))
	for name, file := range map[string]string{"CHECKSUMS_FILE": cfg.Checksum.Name, "INSTALLER_CHECKSUMS_FILE": "checksums-installers.txt"} {
		if !strings.Contains(dashboard, "export const "+name+" = '"+file+"';") {
			t.Errorf("the dashboard has another name for %s", file)
		}
	}
	if !strings.Contains(installers, "/installers/checksums-installers.txt\n") {
		t.Error("agent-installers.yml publishes no checksums-installers.txt")
	}
}

// TestPublishRunsEveryTestShard: publish.yml divides `make test` over the same parts as
// ci.yml, so a part added there cannot go missing here, and the release waits for them.
func TestPublishRunsEveryTestShard(t *testing.T) {
	type job struct {
		Needs    any `yaml:"needs"`
		Strategy struct {
			Matrix struct {
				Include []struct {
					Name  string `yaml:"name"`
					Suite string `yaml:"suite"`
					Shard string `yaml:"shard"`
				} `yaml:"include"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
	}
	jobs := func(file string) map[string]job {
		var w struct {
			Jobs map[string]job `yaml:"jobs"`
		}
		if err := yamlv3.Unmarshal(readRepoFile(t, ".github/workflows/"+file), &w); err != nil {
			t.Fatal(err)
		}
		return w.Jobs
	}
	publish := jobs("publish.yml")
	want, got := jobs("ci.yml")["go"].Strategy.Matrix.Include, publish["test"].Strategy.Matrix.Include
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("publish.yml tests %v, ci.yml %v", got, want)
	}
	for _, id := range []string{"test", "checks"} {
		if !slices.Contains(list(publish["release"].Needs), any(id)) {
			t.Errorf("the release job does not wait for %s", id)
		}
	}
}

// TestOnlyAReleaseSkipsTheTests: publish.yml leaves the tests out only when release.yml has
// checked the candidate in the same run; a candidate and a publish by hand always test (D456).
func TestOnlyAReleaseSkipsTheTests(t *testing.T) {
	type step struct {
		ID   string `yaml:"id"`
		Name string `yaml:"name"`
		Uses string `yaml:"uses"`
		If   string `yaml:"if"`
		Run  string `yaml:"run"`
	}
	type workflow struct {
		On struct {
			Call struct {
				Inputs map[string]struct {
					Default any `yaml:"default"`
				} `yaml:"inputs"`
			} `yaml:"workflow_call"`
			Dispatch struct {
				Inputs map[string]any `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Jobs map[string]struct {
			If      string            `yaml:"if"`
			Outputs map[string]string `yaml:"outputs"`
			With    map[string]string `yaml:"with"`
			Steps   []step            `yaml:"steps"`
		} `yaml:"jobs"`
	}
	read := func(file string) (w workflow) {
		if err := yamlv3.Unmarshal(readRepoFile(t, ".github/workflows/"+file), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	publish, release := read("publish.yml"), read("release.yml")
	if in, ok := publish.On.Call.Inputs["tested"]; !ok || in.Default != false {
		t.Errorf("the input tested of publish.yml is %+v, want false by default", in)
	}
	if _, ok := publish.On.Dispatch.Inputs["tested"]; ok {
		t.Error("a publish by hand can leave out the tests")
	}
	// A job that is skipped takes the jobs after it along.
	if publish.Jobs["test"].If != "" {
		t.Errorf("the test job runs if %q; put the condition on its steps", publish.Jobs["test"].If)
	}
	runs := false
	for _, s := range publish.Jobs["test"].Steps {
		if s.If == "${{ inputs.tested }}" && strings.HasPrefix(s.Run, "echo ") {
			continue
		}
		if s.If != "${{ !inputs.tested }}" {
			t.Errorf("the step %q of the test job runs if %q", s.Name+s.Uses, s.If)
		}
		runs = runs || strings.HasPrefix(s.Run, "make test ")
	}
	if !runs {
		t.Error("the test job does not run make test")
	}
	if with, ok := read("release-candidate.yml").Jobs["publish"].With["tested"]; ok {
		t.Errorf("release-candidate.yml sets tested to %q", with)
	}
	if got := release.Jobs["publish"].With["tested"]; got != "${{ needs.tag.outputs.tested == 'true' }}" {
		t.Errorf("release.yml sets tested to %q", got)
	}
	if got := release.Jobs["tag"].Outputs["tested"]; got != "${{ steps.candidate.outcome == 'success' }}" {
		t.Errorf("the output tested of release.yml is %q", got)
	}
	if i := slices.IndexFunc(release.Jobs["tag"].Steps, func(s step) bool { return s.ID == "candidate" }); i < 0 ||
		!strings.HasPrefix(release.Jobs["tag"].Steps[i].Run, "hack/candidate-published.sh ") {
		t.Error("the step candidate of release.yml does not run hack/candidate-published.sh")
	}
}

// TestReleaseIsDraftUntilComplete: releases are immutable, so everything that adds a file
// runs while the release is a draft, and one job after all of them publishes it (D450).
func TestReleaseIsDraftUntilComplete(t *testing.T) {
	var cfg struct {
		Release struct {
			Draft   bool `yaml:"draft"`
			Replace bool `yaml:"replace_existing_draft"`
		} `yaml:"release"`
	}
	if err := yamlv3.Unmarshal(readRepoFile(t, ".goreleaser.yaml"), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Release.Draft || !cfg.Release.Replace {
		t.Errorf(".goreleaser.yaml publishes the release before the installers are in it: %+v", cfg.Release)
	}
	var w struct {
		Jobs map[string]struct {
			Needs       any               `yaml:"needs"`
			If          string            `yaml:"if"`
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yamlv3.Unmarshal(readRepoFile(t, ".github/workflows/publish.yml"), &w); err != nil {
		t.Fatal(err)
	}
	last := w.Jobs["publish-release"]
	needs := list(last.Needs)
	for id, j := range w.Jobs {
		if id != "publish-release" && j.Permissions["contents"] == "write" && !slices.Contains(needs, any(id)) {
			t.Errorf("%s can write to the release, but publish-release does not wait for it", id)
		}
		for _, s := range j.Steps {
			if (id == "publish-release") != strings.Contains(s.Run, "hack/publish-release.sh") && s.Run != "" {
				t.Errorf("%s: the step %q; only publish-release publishes", id, s.Run)
			}
		}
	}
	for _, id := range []string{"release", "agent-installers", "hostnetwork-image", "supervisor-manifests"} {
		if !slices.Contains(needs, any(id)) {
			t.Errorf("publish-release does not wait for %s", id)
		}
	}
	// agent-installers.yml always skips a job; without a condition that would skip this one.
	if !strings.Contains(last.If, "!cancelled() && !failure()") {
		t.Errorf("publish-release runs if %q", last.If)
	}
	if strings.Contains(string(readRepoFile(t, ".github/workflows/agent-installers.yml")), "gh release download") ||
		strings.Contains(string(readRepoFile(t, "hack/agent-installers.sh")), "gh release") {
		t.Error("the jobs that build the installers read the release, but their token cannot see a draft")
	}
}

// TestPublishRelease runs hack/publish-release.sh with a stand-in for gh.
func TestPublishRelease(t *testing.T) {
	complete := []string{
		"checksums.txt", "checksums.txt.sig", "checksums.txt.pem", "crds.yaml", "install.yaml",
		"checksums-installers.txt", "checksums-installers.txt.sig", "checksums-installers.txt.pem",
		"kudurru-agent_1.2.3_windows_x64_unsigned.msi", "kudurru-agent_1.2.3_windows_arm64_unsigned.msi",
	}
	for name, c := range map[string]struct {
		tag, draft string
		assets     []string
		edit       string // the arguments of gh release edit, empty for none
		ok         bool
	}{
		"a release":                 {"v1.2.3", "true", complete, "release edit v1.2.3 --draft=false --latest", true},
		"a candidate":               {"v1.2.3-rc.1", "true", complete, "release edit v1.2.3-rc.1 --draft=false --prerelease --latest=false", true},
		"published already":         {"v1.2.3", "false", complete, "", true},
		"one installer is missing":  {"v1.2.3", "true", complete[:len(complete)-1], "", false},
		"no installers":             {"v1.2.3", "true", complete[:5], "", false},
		"published, not complete":   {"v1.2.3", "false", complete[:5], "", false},
		"a draft without any files": {"v1.2.3", "true", nil, "", false},
		"no release":                {"v1.2.3", "", nil, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gh := "#!/bin/sh\nif [ \"$2\" = view ]; then [ -n \"$DRAFT\" ] || { echo 'release not found' >&2; exit 1; }; printf '%s\\n' \"$DRAFT\" $ASSETS; else echo \"$*\" >\"$EDITED\"; fi\n"
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(gh), 0o700); err != nil { //nolint:gosec // G306: a program
				t.Fatal(err)
			}
			edited := filepath.Join(dir, "edited")
			cmd := exec.CommandContext(t.Context(), filepath.Join(repoRoot(t), "hack", "publish-release.sh"), c.tag) //nolint:gosec // G204: a script of the repository
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "DRAFT="+c.draft, "ASSETS="+strings.Join(c.assets, " "), "EDITED="+edited)
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.ok {
				t.Errorf("%v\n%s", err, out)
			}
			got, _ := os.ReadFile(edited) //nolint:gosec // G304: a file of this test
			if strings.TrimSpace(string(got)) != c.edit {
				t.Errorf("gh %q, want %q", got, c.edit)
			}
		})
	}
}

// TestSystemdUnit checks the unit's ExecStart against the package layout and
// loads the packaged kudurru.yaml through config.Load.
func TestSystemdUnit(t *testing.T) {
	sections := map[string]map[string]string{}
	var cur string
	sc := bufio.NewScanner(bytes.NewReader(readRepoFile(t, "deploy/systemd/kudurru.service")))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			cur = strings.Trim(line, "[]")
			sections[cur] = map[string]string{}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || cur == "" {
			t.Errorf("malformed unit line %q", line)
			continue
		}
		sections[cur][k] = v
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	svc := sections["Service"]
	if svc["ExecStart"] != "/usr/bin/kudurru serve --config /etc/kudurru/kudurru.yaml" {
		t.Errorf("ExecStart = %q", svc["ExecStart"])
	}
	if svc["User"] != "kudurru" || svc["AmbientCapabilities"] != "CAP_NET_BIND_SERVICE" || svc["StateDirectory"] != "kudurru" {
		t.Errorf("unit must run as kudurru with only CAP_NET_BIND_SERVICE and StateDirectory=kudurru: %v", svc)
	}
	if sections["Install"]["WantedBy"] != "multi-user.target" {
		t.Errorf("unit is not installable")
	}
	body := readRepoFile(t, "deploy/systemd/kudurru.yaml")
	cfg := checkConfig(t, "deploy/systemd/kudurru.yaml", body, nil)
	if cfg.Node.DataDir != "/var/lib/kudurru" {
		t.Errorf("packaged dataDir %s is not the unit's StateDirectory", cfg.Node.DataDir)
	}
	env := readRepoFile(t, "deploy/systemd/kudurru.env")
	for _, line := range strings.Split(string(env), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "#")
		if name, _, ok := strings.Cut(line, "="); ok && strings.HasPrefix(name, "KUDURRU_") {
			if err := checkEnvName(name); err != nil {
				t.Errorf("kudurru.env: %v", err)
			}
		}
	}
}

// digestRefRE matches an image reference pinned as tag@digest.
// koBaseRE is a ko base_image of .goreleaser.yaml: a variable with the
// pinned distroless fallback.
var koBaseRE = regexp.MustCompile(`^\{\{ envOrDefault "([A-Z_]+)" "([^"]+)" \}\}$`)

// koBase splits a ko base_image into its variable and its fallback.
func koBase(ref string) (env, fallback string, ok bool) {
	m := koBaseRE.FindStringSubmatch(ref)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

var digestRefRE = regexp.MustCompile(`^[a-z0-9./-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)

// TestDockerfile keeps the local image equivalent to the release image,
// including the digest-pinned distroless bases of the ko entries.
func TestDockerfile(t *testing.T) {
	s := string(readRepoFile(t, "Dockerfile"))
	var cfg struct {
		Kos []struct {
			ID        string `yaml:"id"`
			BaseImage string `yaml:"base_image"`
		} `yaml:"kos"`
	}
	if err := yamlv3.Unmarshal(readRepoFile(t, ".goreleaser.yaml"), &cfg); err != nil {
		t.Fatal(err)
	}
	base := map[string]string{}
	for _, k := range cfg.Kos {
		_, base[k.ID], _ = koBase(k.BaseImage)
	}
	if base["kudurru"] == "" || base["kudurru-debug"] == "" {
		t.Fatalf("ko entries kudurru and kudurru-debug not found: %v", base)
	}
	for _, want := range []string{"CGO_ENABLED=0", "FROM " + base["kudurru"] + " AS release", "FROM " + base["kudurru-debug"] + " AS debug", "USER 65532:65532", `"kudurru", "health", "--ready"`} {
		if !strings.Contains(s, want) {
			t.Errorf("Dockerfile lacks %q", want)
		}
	}
	if i, j := strings.Index(s, "AS debug"), strings.Index(s, "AS release"); i > j {
		t.Errorf("the release stage must be last so a plain docker build produces it")
	}
	// ko's layout, which the derived images copy from either image.
	if !strings.Contains(s, "COPY --from=build /out/kudurru /ko-app/kudurru") || !strings.Contains(s, `ENTRYPOINT ["/ko-app/kudurru"]`) {
		t.Errorf("the Dockerfile must put the binary where ko does (/ko-app/kudurru)")
	}
	for _, f := range []string{"images/dnsdist/Dockerfile", "images/keepalived/Dockerfile"} {
		if !strings.Contains(string(readRepoFile(t, f)), "COPY --from=kudurru /ko-app/kudurru /usr/local/bin/kudurru") {
			t.Errorf("%s must copy /ko-app/kudurru, the path of the ko release image", f)
		}
	}
	// The -hostnetwork variant: the ko binary with the file capability, on
	// the base of the kudurru ko entry.
	hn := string(readRepoFile(t, "images/hostnetwork/Dockerfile"))
	for _, want := range []string{"FROM " + base["kudurru"] + "\n", "COPY --from=kudurru /ko-app/kudurru",
		"ARG DHCP_CAPABILITIES=false", "false) file_caps=cap_net_bind_service=ep", "true) file_caps=cap_net_bind_service,cap_net_raw=ep",
		`setcap "$file_caps" /out/kudurru`, `test "$(getcap /out/kudurru)" = "/out/kudurru $file_caps"`,
		"USER 65532:65532", `ENTRYPOINT ["/ko-app/kudurru"]`} {
		if !strings.Contains(hn, want) {
			t.Errorf("images/hostnetwork/Dockerfile lacks %q", want)
		}
	}
	// The ko images' base, on the distroless image of the kudurru ko entry.
	kb := string(readRepoFile(t, "images/base/Dockerfile"))
	if !strings.Contains(kb, "ARG BASE_IMAGE="+base["kudurru"]+"\n") || !strings.Contains(kb, "USER 65532:65532") {
		t.Errorf("images/base/Dockerfile must default BASE_IMAGE to %s and run as 65532", base["kudurru"])
	}
	// Every image has the three SQLite mount targets (0755) and /run/kudurru (1777) owned
	// by 65532: a fresh named volume takes their owner and mode
	// (hack/volume-check.sh runs the images).
	for f, src := range map[string]string{"Dockerfile": s, "images/hostnetwork/Dockerfile": hn, "images/base/Dockerfile": kb} {
		for _, want := range []string{"chmod 0755 /out/var/lib/kudurru /out/var/lib/kudurru-querylog /out/var/lib/kudurru-local && chmod 1777 /out/run/kudurru", "chown 65532:65532 /out/var/lib/kudurru /out/var/lib/kudurru-querylog /out/var/lib/kudurru-local /out/run/kudurru", " /out/var/lib/ /var/lib/\n", " /out/run/ /run/\n"} {
			if !strings.Contains(src, want) {
				t.Errorf("%s lacks %q (the writable directories)", f, want)
			}
		}
	}
}

// TestSupervisorVersions keeps the chart's default supervisor image tags
// (<program version>-k<appVersion>) on the versions the release builds:
// publish.yml tags kudurru-dnsdist with the version of the FROM line in
// images/dnsdist/Dockerfile, which Dependabot bumps, and kudurru-keepalived
// with KEEPALIVED_VERSION. kudurrutest.DnsdistImage, the program of the live
// dnsdist suites, must be that same FROM reference.
func TestSupervisorVersions(t *testing.T) {
	var values struct {
		Edge struct {
			DnsdistVersion string `yaml:"dnsdistVersion"`
		} `yaml:"edge"`
		VIP struct {
			Keepalived struct {
				KeepalivedVersion string `yaml:"keepalivedVersion"`
			} `yaml:"keepalived"`
		} `yaml:"vip"`
	}
	if err := yamlv3.Unmarshal(readRepoFile(t, "deploy/helm/kudurru/values.yaml"), &values); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^FROM (powerdns/dnsdist-\d+:([^@\s]+)@sha256:[0-9a-f]{64})$`).FindStringSubmatch(string(readRepoFile(t, "images/dnsdist/Dockerfile")))
	if m == nil || !digestRefRE.MatchString(m[1]) {
		t.Fatalf("images/dnsdist/Dockerfile needs a literal FROM powerdns/dnsdist-<series>:<version>@sha256:<digest> (Dependabot, publish.yml)")
	}
	if got := values.Edge.DnsdistVersion; got != m[2] {
		t.Errorf("values.yaml edge.dnsdistVersion is %q, images/dnsdist/Dockerfile builds dnsdist %s", got, m[2])
	}
	// The live dnsdist suites run the same upstream image by digest (D383).
	if kudurrutest.DnsdistImage != m[1] {
		t.Errorf("kudurrutest.DnsdistImage is %q, images/dnsdist/Dockerfile builds FROM %s", kudurrutest.DnsdistImage, m[1])
	}
	k := regexp.MustCompile(`(?m)^ARG KEEPALIVED_VERSION=(\S+)$`).FindStringSubmatch(string(readRepoFile(t, "images/keepalived/Dockerfile")))
	if k == nil {
		t.Fatal("images/keepalived/Dockerfile has no ARG KEEPALIVED_VERSION")
	}
	if got := values.VIP.Keepalived.KeepalivedVersion; got != k[1] {
		t.Errorf("values.yaml vip.keepalived.keepalivedVersion is %q, images/keepalived/Dockerfile builds keepalived %s", got, k[1])
	}
	if !strings.Contains(string(readRepoFile(t, "Makefile")), "EDGE_DNSDIST_IMAGE    ?= $(shell sed -n 's/^FROM \\(powerdns") {
		t.Errorf("the Makefile's EDGE_DNSDIST_IMAGE must come from the FROM line of images/dnsdist/Dockerfile")
	}
}

// TestVersionFile checks VERSION, the source of the release candidate and
// release tags (hack/release-tag.sh) and of RELEASE_VERSION in the Makefile.
func TestVersionFile(t *testing.T) {
	v := strings.TrimSpace(string(readRepoFile(t, "VERSION")))
	if !regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(v) {
		t.Errorf("VERSION is %q, want MAJOR.MINOR.PATCH without a v or a suffix", v)
	}
	if !strings.Contains(string(readRepoFile(t, "Makefile")), "RELEASE_VERSION := $(shell tr -d '[:space:]' < VERSION") {
		t.Errorf("the Makefile's RELEASE_VERSION must come from VERSION")
	}
	for _, path := range []string{"deploy/helm/kudurru/Chart.yaml", "deploy/helm/kudurru-crds/Chart.yaml"} {
		var chart map[string]any
		if err := yamlv3.Unmarshal(readRepoFile(t, path), &chart); err != nil {
			t.Fatal(err)
		}
		if chart["version"] != v || chart["appVersion"] != v {
			t.Errorf("%s must match VERSION=%s; run make version-sync", path, v)
		}
	}
}

func TestVersionSyncScript(t *testing.T) {
	cmd := exec.Command("python3", "hack/test_sync_version.py")
	cmd.Dir = repoRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("version synchronization: %v\n%s", err, out)
	}
}

// TestReleaseTagScript runs hack/release-tag.sh in a scratch repository
// through a release cycle: candidates, a release, re-runs and the refusals.
func TestReleaseTagScript(t *testing.T) {
	for _, tool := range []string{"git", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "hack"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hack", "release-tag.sh"), readRepoFile(t, "hack/release-tag.sh"), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...) //nolint:gosec // the test drives git in its scratch repository with its own arguments
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(version, file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if file != "" {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", "c")
	}
	// run returns the key=value output, or the error message with ok false.
	run := func(mode string) (map[string]string, string, bool) {
		t.Helper()
		cmd := exec.Command("bash", "hack/release-tag.sh", mode) //nolint:gosec // mode is one of the test's own literals
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GITHUB_OUTPUT=")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, stderr.String(), false
		}
		out := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
			k, v, _ := strings.Cut(line, "=")
			out[k] = v
		}
		return out, "", true
	}
	want := func(mode string, kv ...string) {
		t.Helper()
		out, msg, ok := run(mode)
		if !ok {
			t.Fatalf("%s failed: %s", mode, msg)
		}
		for i := 0; i < len(kv); i += 2 {
			if out[kv[i]] != kv[i+1] {
				t.Errorf("%s: %s = %q, want %q (%v)", mode, kv[i], out[kv[i]], kv[i+1], out)
			}
		}
	}
	refuse := func(mode, contains string) {
		t.Helper()
		out, msg, ok := run(mode)
		if ok {
			t.Fatalf("%s succeeded with %v, want a refusal containing %q", mode, out, contains)
		}
		if !strings.Contains(msg, contains) {
			t.Errorf("%s: %q does not contain %q", mode, msg, contains)
		}
	}

	git("init", "-q", "-b", "main")
	commit("v0.1", "")
	refuse("rc", "want MAJOR.MINOR.PATCH")
	commit("0.1.0", "a")
	want("rc", "version", "0.1.0", "tag", "v0.1.0-rc.1", "exists", "false", "previous", "")
	refuse("release", "no release candidate for 0.1.0")
	git("tag", "-a", "v0.1.0-rc.1", "-m", "rc.1")
	want("rc", "tag", "v0.1.0-rc.1", "exists", "true")
	for n := 2; n <= 10; n++ {
		commit("0.1.0", "")
		git("tag", "v0.1.0-rc."+strconv.Itoa(n))
	}
	commit("0.1.0", "b")
	want("rc", "tag", "v0.1.0-rc.11", "previous", "v0.1.0-rc.10")
	refuse("release", "does not match v0.1.0-rc.10")
	git("tag", "v0.1.0-rc.11")
	want("release", "tag", "v0.1.0", "exists", "false", "previous", "", "rc", "v0.1.0-rc.11")
	git("tag", "-a", "v0.1.0", "-m", "v0.1.0")
	want("release", "tag", "v0.1.0", "exists", "true")
	refuse("rc", "v0.1.0 is already released")
	commit("0.1.0", "c")
	refuse("release", "v0.1.0 is already released")
	commit("0.2.0", "")
	want("rc", "tag", "v0.2.0-rc.1", "previous", "v0.1.0")
	git("tag", "v0.2.0-rc.1")
	want("release", "tag", "v0.2.0", "previous", "v0.1.0", "rc", "v0.2.0-rc.1")
}

// TestWorkflowActionsPinned: every third-party action in the workflows is
// pinned by commit SHA with its version as a comment (Dependabot updates
// both, .github/dependabot.yml); local reusable workflows are exempt.
func TestWorkflowActionsPinned(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot(t), ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("workflows: %v %v", files, err)
	}
	uses := regexp.MustCompile(`(?m)^\s*(?:-\s+)?uses:\s*(\S+)(.*)$`)
	pinned := regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)
	version := regexp.MustCompile(`^\s+# v\d+\.\d+\.\d+$`)
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // repository files
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range uses.FindAllStringSubmatch(string(b), -1) {
			ref, rest := m[1], m[2]
			if strings.HasPrefix(ref, "./") {
				continue
			}
			if !pinned.MatchString(ref) || !version.MatchString(rest) {
				t.Errorf("%s: %s%s is not pinned as owner/repo@<sha> # vX.Y.Z", filepath.Base(f), ref, rest)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot(t), ".github", "dependabot.yml")); err != nil {
		t.Errorf("the github-actions pins need .github/dependabot.yml: %v", err)
	}
}
