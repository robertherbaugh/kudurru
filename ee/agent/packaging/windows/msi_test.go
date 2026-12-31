package windows_test

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tables reads tables.txt. build-msi.sh refuses a package whose tables differ from it, so
// what holds for this file holds for every package.
func tables(t *testing.T) map[string][][]string {
	t.Helper()
	b, err := os.ReadFile("tables.txt")
	if err != nil {
		t.Fatal(err)
	}
	out, name := map[string][][]string{}, ""
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.Contains(line, "\t"):
			name = line[1 : len(line)-1]
		default:
			out[name] = append(out[name], strings.Split(line, "\t"))
		}
	}
	return out
}

func row(t *testing.T, table [][]string, key string) []string {
	t.Helper()
	i := slices.IndexFunc(table, func(r []string) bool { return r[0] == key })
	if i < 0 {
		t.Fatalf("there is no %s", key)
	}
	return table[i]
}

const (
	program, deferred, asSystem, hidden = 18, 1024, 2048, 8192

	system = "S-1-5-18"
	person = "S-1-5-21-1-2-3-1001"
)

// TestActions: what runs as SYSTEM, when, and what a log shows of it (dev-docs/
// device-agent.md 11.10, rule 6, and 15.2).
func TestActions(t *testing.T) {
	all := tables(t)
	sequence := all["InstallExecuteSequence"]
	place := func(action string) int {
		n, err := strconv.Atoi(row(t, sequence, action)[2])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	var agents []string
	for _, r := range all["CustomAction"] {
		kind, err := strconv.Atoi(r[1])
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case kind == 51: // sets a property
			if r[2] != "HIDE_TRAY" && r[2] != "ALLOW_SERVER" {
				t.Errorf("%s sets %s", r[0], r[2])
			}
		case kind == program|deferred|asSystem|hidden && r[2] == "FAgent":
			agents = append(agents, r[0])
			if at := place(r[0]); at <= place("InstallInitialize") || at >= place("InstallFinalize") {
				t.Errorf("%s is not in the transaction", r[0])
			}
		default:
			t.Errorf("the action %s has the type %d", r[0], kind)
		}
	}
	if place("AgentInstall") <= place("InstallServices") || place("AgentInstall") >= place("StartServices") {
		t.Error("the state must be ready after the service is registered and before it starts")
	}
	for _, a := range []string{"AgentRemove", "AgentRemoveManaged"} {
		if place(a) >= place("StopServices") {
			t.Errorf("%s would find a stopped service, and stop it for a wrong code", a)
		}
	}
	if old := place("RemoveExistingProducts"); old <= place("InstallInitialize") || old >= place("ProcessComponents") {
		t.Error("the old version is removed outside of the transaction")
	}

	foreign := map[string]string{"ENROLL_LINK": "kdl1_x", "REENROLL": "1", "REMOVAL_CODE": "x", "ALLOW_SERVER": "1"}
	with := func(more ...string) map[string]string {
		out := maps.Clone(foreign)
		out["UserSID"] = person
		for i := 0; i < len(more); i += 2 {
			out[more[i]] = more[i+1]
		}
		return out
	}
	for _, c := range []struct {
		name  string
		given map[string]string
		runs  string
	}{
		{"first installation", with(), "AgentInstall"},
		{"first installation by software management", with("UserSID", system), "AgentInstall"},
		{"upgrade", with("WIX_UPGRADE_DETECTED", "{A}"), "AgentInstall"},
		{"the old version in an upgrade", with("Installed", "1", "REMOVE", "ALL", "UPGRADINGPRODUCTCODE", "{B}"), ""},
		{"the old version in an upgrade by software management", with("Installed", "1", "REMOVE", "ALL", "UPGRADINGPRODUCTCODE", "{B}", "UserSID", system), ""},
		{"repair", with("Installed", "1", "REINSTALL", "ALL", "REINSTALLMODE", "amus"), ""},
		{"repair as the system account", with("Installed", "1", "REINSTALL", "ALL", "UserSID", system), ""},
		{"change", with("Installed", "1", "ADDLOCAL", "ALL"), ""},
		{"again without any change", with("Installed", "1"), ""},
		{"removal of a part", with("Installed", "1", "REMOVE", "Tray"), ""},
		{"removal by a person", with("Installed", "1", "REMOVE", "ALL"), "AgentRemove"},
		{"removal by software management", with("Installed", "1", "REMOVE", "ALL", "UserSID", system), "AgentRemoveManaged"},
	} {
		var runs []string
		for _, a := range agents {
			if holds(t, row(t, sequence, a)[1], c.given) {
				runs = append(runs, a)
			}
		}
		if got := strings.Join(runs, " "); got != c.runs {
			t.Errorf("%s runs %q, want %q", c.name, got, c.runs)
		}
	}
	for _, name := range []string{"AdminExecuteSequence", "AdminUISequence", "AdvtExecuteSequence", "InstallUISequence"} {
		for _, r := range all[name] {
			if slices.ContainsFunc(all["CustomAction"], func(a []string) bool { return a[0] == r[0] }) {
				t.Errorf("%s runs in %s", r[0], name)
			}
		}
	}
	for _, name := range []string{"Binary", "Control", "Dialog"} {
		if all[name] != nil {
			t.Errorf("the package has a table %s", name)
		}
	}
}

// TestProperties: which properties a log hides, and which ones Windows drops when somebody
// without administrator rights starts the installation.
func TestProperties(t *testing.T) {
	all := tables(t)
	hides := strings.Split(row(t, all["Property"], "MsiHiddenProperties")[1], ";")
	passes := strings.Split(row(t, all["Property"], "SecureCustomProperties")[1], ";")
	for _, name := range []string{"ENROLL_LINK", "REMOVAL_CODE"} {
		if !slices.Contains(hides, name) {
			t.Errorf("a log would show %s", name)
		}
	}
	for _, name := range []string{"ENROLL_LINK", "REENROLL", "HIDE_TRAY", "ALLOW_SERVER", "REMOVAL_CODE"} {
		if slices.Contains(passes, name) {
			t.Errorf("a normal user could set %s", name)
		}
		if slices.ContainsFunc(all["Property"], func(r []string) bool { return r[0] == name }) {
			t.Errorf("%s has a value in the package", name)
		}
	}
	command := row(t, all["CustomAction"], "AgentInstall")[3]
	for _, name := range []string{"ENROLL_LINK", "REENROLL", "HIDE_TRAY", "ALLOW_SERVER", "REMOVAL_CODE"} {
		if !strings.Contains(command, `"[`+name+`]"`) {
			t.Errorf("the installation does not pass %s", name)
		}
	}
	// A name with a small letter cannot be set on the command line, so nobody moves the
	// program to a folder that others can change (11.10, rule 1).
	for _, r := range all["Directory"] {
		if r[0] == strings.ToUpper(r[0]) && r[0] != "TARGETDIR" {
			t.Errorf("the folder %s can be chosen on the command line", r[0])
		}
	}
	if r := row(t, all["Component"], "Main"); r[2] != "AgentFolder" {
		t.Errorf("the program is in %s", r[2])
	}

	server := all["LaunchCondition"]
	i := slices.IndexFunc(server, func(r []string) bool { return strings.Contains(r[0], "MsiNTProductType") })
	if i < 0 {
		t.Fatal("nothing asks for ALLOW_SERVER")
	}
	for _, c := range []struct {
		given map[string]string
		want  bool
	}{
		{map[string]string{"MsiNTProductType": "1"}, true},
		{map[string]string{"MsiNTProductType": "2"}, false},
		{map[string]string{"MsiNTProductType": "3"}, false},
		{map[string]string{"MsiNTProductType": "3", "ALLOW_SERVER": "0"}, false},
		{map[string]string{"MsiNTProductType": "3", "ALLOW_SERVER": "1"}, true},
		{map[string]string{"MsiNTProductType": "3", "Installed": "1"}, true},
	} {
		if got := holds(t, server[i][0], c.given); got != c.want {
			t.Errorf("%v: %v", c.given, got)
		}
	}
	icon := row(t, all["Component"], "TrayStart")[4]
	for value, want := range map[string]bool{"": true, "0": true, "1": false} {
		if holds(t, icon, map[string]string{"HIDE_TRAY": value}) != want {
			t.Errorf("the icon with HIDE_TRAY=%s", value)
		}
	}
}

// TestNoAdvertising: "msiexec /i ... ADVERTISE=ALL" for an installed package takes the
// service and the programs away and leaves an icon. That is no removal, so no action runs:
// nobody would ask for the code, and nobody would give DNS back. The attribute (8,
// msidbFeatureAttributesDisallowAdvertise) makes Windows do a complete removal instead, with
// the code and the actions of one.
func TestNoAdvertising(t *testing.T) {
	const disallowAdvertise, favorAdvertise = 8, 4
	features := tables(t)["Feature"]
	if len(features) == 0 {
		t.Fatal("no feature")
	}
	for _, f := range features {
		if bits, err := strconv.Atoi(f[7]); err != nil || bits&disallowAdvertise == 0 || bits&favorAdvertise != 0 {
			t.Errorf("the feature %s can be advertised: attributes %s", f[0], f[7])
		}
	}
}

// TestSameNames: the package registers what the program itself would.
func TestSameNames(t *testing.T) {
	all := tables(t)
	s := row(t, all["ServiceInstall"], "AgentService")
	source, err := os.ReadFile("../../platform/oswin/service_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ServiceName = "` + s[1] + `"`, `serviceTitle = "` + s[2] + `"`, `serviceAbout = "` + s[12] + `"`} {
		if !strings.Contains(string(source), want) {
			t.Errorf("the program does not have %s", want)
		}
	}
	// "kudurru-agent uninstall" knows the package by this value.
	if !slices.ContainsFunc(all["Registry"], func(r []string) bool {
		return r[1] == "2" && strings.Contains(string(source), "keyPackage = `"+r[2]+"`") && r[3] == "Product" && r[4] == "[ProductCode]" && r[5] == "Choices"
	}) {
		t.Error("the package does not leave its product code")
	}
	// Windows starts the icon without its window; a person who clicks on it wants to see it.
	if !slices.ContainsFunc(all["Registry"], func(r []string) bool {
		return r[1] == "2" && strings.HasSuffix(r[2], `\CurrentVersion\Run`) && r[4] == `"[#FTray]" icon` && r[5] == "TrayStart"
	}) {
		t.Error("the icon does not start with the session, or it opens a window")
	}
	if s := row(t, all["Shortcut"], "Icon"); s[4] != "[#FTray]" || s[5] != "" {
		t.Errorf("the entry of the start menu: %q", s)
	}
	const ownProcess, automatic, normal = "16", "2", "1"
	if s[3] != ownProcess || s[4] != automatic || s[5] != normal || s[7] != "Dnscache[~][~]" || s[8] != "" || s[9] != "" || s[10] != "run" || s[11] != "Main" {
		t.Errorf("the service: %q", s)
	}
	for _, f := range all["File"] {
		if f[4] != "VERSION.0" || f[5] != "1033" {
			t.Errorf("%s would not be replaced by an upgrade: %q", f[0], f)
		}
	}
	if all["MsiFileHash"] != nil {
		t.Error("a file with a version has no hash")
	}
	// They never change, or an upgrade would leave two agents.
	if got := row(t, all["Property"], "UpgradeCode")[1]; got != "{A0074BCB-89CF-41E4-8251-62D7B614439C}" {
		t.Errorf("upgrade code %s", got)
	}
	for name, code := range map[string]string{
		"Main": "{5E7C398F-73C6-47DC-9AA2-88534E0BF623}", "Tray": "{8BA21CB1-52E2-471E-87FC-E75E64FEFCDA}",
		"Choices": "{E41CF502-9816-47E3-8183-3177FBB52627}", "TrayStart": "{2B945DB0-AF2D-4FA5-97CA-A19B968893D9}",
	} {
		if got := row(t, all["Component"], name)[1]; got != code {
			t.Errorf("component %s: %s", name, got)
		}
	}
}

var words = regexp.MustCompile(`"[^"]*"|<>|=|\w+`)

// holds decides a condition as Windows Installer does: a name is true when it has a value,
// NOT binds more than AND, AND more than OR. The conditions here use nothing else.
func holds(t *testing.T, condition string, given map[string]string) bool {
	t.Helper()
	list := words.FindAllString(condition, -1)
	if strings.Join(list, "") != strings.ReplaceAll(condition, " ", "") {
		t.Fatalf("this test does not know %q", condition)
	}
	next := func() string {
		if len(list) == 0 {
			return ""
		}
		return list[0]
	}
	take := func() string { w := next(); list = list[1:]; return w }
	value := func(w string) string {
		if w[0] == '"' {
			return w[1 : len(w)-1]
		}
		if w[0] >= '0' && w[0] <= '9' {
			return w
		}
		return given[w]
	}
	var term func() bool
	term = func() bool {
		w := take()
		if w == "NOT" {
			return !term()
		}
		switch next() {
		case "=":
			take()
			return value(w) == value(take())
		case "<>":
			take()
			return value(w) != value(take())
		}
		return value(w) != ""
	}
	and := func() bool {
		all := term()
		for next() == "AND" {
			take()
			b := term()
			all = all && b
		}
		return all
	}
	one := and()
	for next() == "OR" {
		take()
		b := and()
		one = one || b
	}
	if len(list) != 0 {
		t.Fatalf("this test does not know %q", condition)
	}
	return one
}

// build runs the script and returns its exit code and what it wrote.
func build(t *testing.T, script string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{script}, args...)...) //nolint:gosec // G204: the script of this package
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errs.String()
}

func TestWrongUse(t *testing.T) {
	const script = "./build-msi.sh"
	folder := func(names ...string) string {
		dir := t.TempDir()
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("MZ"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for _, c := range []struct {
		name string
		args []string
		code int
		says string
	}{
		{"nothing", nil, 2, "usage"},
		{"another processor", []string{"-version", "1.2.3", "-arch", "x86", "-dir", folder()}, 2, "usage"},
		{"no version", []string{"-version", "1.2", "-arch", "x64", "-dir", folder()}, 2, "usage"},
		{"a version with a command", []string{"-version", "1.2.3;id", "-arch", "x64", "-dir", folder()}, 2, "usage"},
		{"a version without a value", []string{"-arch", "x64", "-version"}, 2, "usage"},
		{"a version that Windows cannot have", []string{"-version", "256.0.0", "-arch", "x64", "-dir", folder()}, 1, "256.0.0"},
		{"no folder", []string{"-version", "1.2.3", "-arch", "x64", "-dir", "/nonexistent"}, 1, "does not exist"},
		{"one program", []string{"-version", "1.2.3", "-arch", "x64", "-dir", folder("kudurru-agent.exe")}, 1, "both programs"},
		{"one program twice", []string{"-version", "1.2.3", "-arch", "x64", "-dir", folder("kudurru-agent.exe", "kudurru-agent_unsigned.exe")}, 1, "twice"},
		{"three programs", []string{"-version", "1.2.3", "-arch", "x64", "-dir", folder("kudurru-agent.exe", "kudurru-agent_unsigned.exe", "kudurru-agent-tray.exe")}, 1, "both programs once"},
		{"programs without resources", []string{"-version", "1.2.3", "-arch", "x64", "-dir", folder("kudurru-agent.exe", "kudurru-agent-tray.exe")}, 1, "agent-winres"},
	} {
		code, _, stderr := build(t, script, c.args...)
		if code != c.code || !strings.Contains(stderr, c.says) {
			t.Errorf("%s: exit %d, want %d\n%s", c.name, code, c.code, stderr)
		}
	}
}

// TestBuild makes packages in a container, from small programs in place of the agent. It
// needs Docker and the package servers of Debian, so it only runs on demand; the release
// and the Windows workflow run the script itself.
func TestBuild(t *testing.T) {
	if os.Getenv("KUDURRU_AGENT_MSI_TESTS") != "1" {
		t.Skip("set KUDURRU_AGENT_MSI_TESTS=1 to build packages with Docker")
	}
	const here, version = "ee/agent/packaging/windows", "1.2.3"
	root := t.TempDir()
	repository, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, b []byte) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700), os.WriteFile(filepath.Join(root, name), b, 0o600)); err != nil { //nolint:gosec // G703: a folder of the test
			t.Fatal(err)
		}
	}
	for _, name := range []string{here + "/agent.wxs", here + "/tables.txt", here + "/build-msi.sh", "branding/assets/favicon.ico"} {
		b, err := os.ReadFile(filepath.Join(repository, name)) //nolint:gosec // G304: a file of the repository
		if err != nil {
			t.Fatal(err)
		}
		put(name, b)
	}
	put("go.mod", []byte("module small\n"))
	names := []string{"kudurru-agent", "kudurru-agent-tray"}
	for _, name := range names {
		put("ee/agent/cmd/"+name+"/main.go", []byte("package main\n\nfunc main() {}\n"))
	}
	run := func(dir string, env []string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), args[0], args[1:]...) //nolint:gosec // G204: programs of this test
		cmd.Dir, cmd.Env = dir, append(append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-p=2"), env...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%q: %v\n%s", args, err, b)
		}
	}
	run(repository, nil, "go", "run", "./hack/agent-winres", "-root", root, "-version", version)
	script := filepath.Join(root, here, "build-msi.sh")
	programs := func(t *testing.T, arch, end string) string {
		t.Helper()
		dir := t.TempDir()
		for _, name := range names {
			run(root, []string{"GOOS=windows", "GOARCH=" + arch}, "go", "build", "-o", filepath.Join(dir, name+end+".exe"), "./ee/agent/cmd/"+name)
		}
		return dir
	}
	for _, c := range []struct{ arch, goarch, end string }{{"x64", "amd64", ""}, {"arm64", "arm64", "_unsigned"}} {
		t.Run(c.arch, func(t *testing.T) {
			dir := programs(t, c.goarch, c.end)
			code, stdout, stderr := build(t, script, "-version", "v"+version, "-arch", c.arch, "-dir", dir)
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, stderr)
			}
			want := filepath.Join(dir, "kudurru-agent_"+version+"_windows_"+c.arch+c.end+".msi")
			if strings.TrimSpace(stdout) != want {
				t.Errorf("%q, want %q", stdout, want)
			}
			if b, err := os.ReadFile(want); err != nil || !bytes.HasPrefix(b, []byte("\xd0\xcf\x11\xe0")) { //nolint:gosec // G304: made by the script
				t.Errorf("no package: %v", err)
			}
			if code, _, stderr := build(t, script, "-version", version, "-arch", map[string]string{"x64": "arm64", "arm64": "x64"}[c.arch], "-dir", dir); code != 1 || !strings.Contains(stderr, "is not for") {
				t.Errorf("programs for another processor: exit %d\n%s", code, stderr)
			}
			if code, _, stderr := build(t, script, "-version", "1.2.4", "-arch", c.arch, "-dir", dir); code != 1 || !strings.Contains(stderr, "agent-winres") {
				t.Errorf("programs of another version: exit %d\n%s", code, stderr)
			}
		})
	}
	source, err := os.ReadFile("agent.wxs")
	if err != nil {
		t.Fatal(err)
	}
	dir := programs(t, "amd64", "")
	for name, change := range map[string][2]string{
		"a repair would enroll":    {"NOT Installed AND NOT REMOVE<", "NOT REMOVE<"},
		"a log would hold a link":  {"ENROLL_LINK;REMOVAL_CODE", "REMOVAL_CODE"},
		"a user could choose":      {`Id="ARPNOMODIFY" Value="1"`, `Id="SecureCustomProperties" Value="ENROLL_LINK"`},
		"another folder":           {`Id="AgentFolder"`, `Id="AGENTFOLDER"`},
		"an action before its due": {`Sequence="1850"`, `Sequence="1450"`},
		"advertising":              {` AllowAdvertise="no"`, ``},
	} {
		changed := strings.ReplaceAll(string(source), change[0], change[1])
		if changed == string(source) {
			t.Fatalf("%s: nothing was changed", name)
		}
		put(here+"/agent.wxs", []byte(changed))
		if code, stdout, stderr := build(t, script, "-version", version, "-arch", "x64", "-dir", dir); code != 1 || stdout != "" {
			t.Errorf("%s: exit %d\n%s", name, code, stderr)
		} else if !strings.Contains(stderr, "tables.txt") && !strings.Contains(stderr, "was not built") {
			t.Errorf("%s: %s", name, stderr)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.msi")); left != nil {
		t.Errorf("a refused package was kept: %q", left)
	}
}
