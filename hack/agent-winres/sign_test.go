package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const signScript = "../agent-sign-windows.sh"

// complete is what a release has when a stored secret proves the identity.
var complete = []string{
	"AZURE_TENANT_ID=tenant-1", "AZURE_CLIENT_ID=client-1", "AZURE_CLIENT_SECRET=s3cr3t&=x", "AZURE_SIGNING_ENDPOINT=https://eus.codesigning.azure.net",
	"AZURE_SIGNING_ACCOUNT=account-1", "AZURE_SIGNING_PROFILE=profile-1",
}

func without(name string) []string {
	return slices.DeleteFunc(slices.Clone(complete), func(s string) bool { return strings.HasPrefix(s, name+"=") })
}

type signing struct {
	dir, tools string
	files      []string
}

// newSigning makes files to sign and a folder with stand-ins for curl and java, which write
// down how they are called. Nothing of the test reaches the network.
func newSigning(t *testing.T, names ...string) *signing {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("the script needs jq")
	}
	s := &signing{dir: t.TempDir(), tools: t.TempDir()}
	for _, n := range names {
		s.files = append(s.files, filepath.Join(s.dir, n))
		if err := os.WriteFile(filepath.Join(s.dir, n), []byte("content of "+n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"curl": `echo "curl $*" >>"$CALLS"
for a in "$@"; do case $a in *@/*) file=${a#*@}; echo "$(basename "$file"): $(cat "$file")" >>"$CALLS";; esac; done
out=
while [ $# -gt 1 ]; do [ "$1" != --output ] || out=$2; shift; done
[ -z "$out" ] || echo jar >"$out"
case $1 in
https://oidc.test/*) echo '{"value":"job-token"}' ;;
https://login.microsoftonline.com/*) [ -z "$REFUSED" ] || exit 22; echo '{"access_token":"azure-token"}' ;;
esac`,
		"java": `echo "java $* token=$JSIGN_TOKEN" >>"$CALLS"; [ -z "$BROKEN" ]`,
		// The real jar has several megabytes, so its sum is only noted.
		"sha256sum": `if [ -n "$REALSUM" ]; then exec /usr/bin/sha256sum "$@"; fi; echo "sum $(cut -d' ' -f1)" >>"$CALLS"`,
	} {
		if err := os.WriteFile(filepath.Join(s.tools, name), []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil { //nolint:gosec // G306: a program of the test
			t.Fatal(err)
		}
	}
	return s
}

func (s *signing) run(t *testing.T, env []string, files ...string) (code int, stdout, stderr, calls string) {
	t.Helper()
	note := filepath.Join(s.tools, "calls")
	_ = os.Remove(note)
	var out, errs bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{signScript}, files...)...) //nolint:gosec // G204: the script beside this folder
	cmd.Env = append([]string{"PATH=" + s.tools + ":" + os.Getenv("PATH"), "HOME=" + s.tools, "TMPDIR=" + s.tools, "CALLS=" + note}, env...)
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(note) //nolint:gosec // G304: a file of the test
	if left, _ := filepath.Glob(filepath.Join(s.tools, "tmp.*")); left != nil {
		t.Errorf("left behind: %q", left)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errs.String(), string(b)
}

func names(t *testing.T, dir string) string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

// TestSignWithout: a build without credentials is a preview and says so in its name
// (dev-docs/device-agent.md 15.3).
func TestSignWithout(t *testing.T) {
	const msi = "kudurru-agent_1.2.3_windows_x64.msi"
	for name, env := range map[string][]string{
		"none":     nil,
		"empty":    {"AZURE_TENANT_ID=", "AZURE_CLIENT_ID=", "AZURE_CLIENT_SECRET=", "AZURE_SIGNING_ENDPOINT=", "AZURE_SIGNING_ACCOUNT=", "AZURE_SIGNING_PROFILE="},
		"only job": {"ACTIONS_ID_TOKEN_REQUEST_URL=https://oidc.test/?a=1", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=x"},
	} {
		s := newSigning(t, "kudurru-agent.exe", msi, "done_unsigned.msi")
		code, stdout, stderr, calls := s.run(t, env, s.files...)
		if code != 0 || !strings.HasPrefix(stdout, "not signed: no credentials\n") || calls != "" {
			t.Errorf("%s: exit %d\n%s%s%s", name, code, stdout, stderr, calls)
		}
		if got := names(t, s.dir); got != "done_unsigned.msi kudurru-agent_1.2.3_windows_x64_unsigned.msi kudurru-agent_unsigned.exe" {
			t.Errorf("%s: %s", name, got)
		}
		if b, _ := os.ReadFile(filepath.Join(s.dir, "kudurru-agent_unsigned.exe")); string(b) != "content of kudurru-agent.exe" {
			t.Errorf("%s: the file has changed", name)
		}
	}
}

func TestSignPartly(t *testing.T) {
	for _, missing := range []string{"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_SIGNING_ENDPOINT", "AZURE_SIGNING_ACCOUNT", "AZURE_SIGNING_PROFILE", "AZURE_CLIENT_SECRET"} {
		s := newSigning(t, "a.exe")
		for _, env := range [][]string{without(missing), append(without(missing), missing+"=")} {
			code, stdout, stderr, calls := s.run(t, env, s.files...)
			if code != 1 || stdout != "" || calls != "" || !strings.Contains(stderr, missing) || strings.Contains(stderr, "s3cr3t") {
				t.Errorf("without %s: exit %d\n%s%s%s", missing, code, stdout, stderr, calls)
			}
		}
		if got := names(t, s.dir); got != "a.exe" {
			t.Errorf("without %s: %s", missing, got)
		}
	}
	s := newSigning(t, "a.exe")
	if code, _, stderr, _ := s.run(t, []string{"AZURE_CLIENT_SECRET=s3cr3t"}, s.files...); code != 1 || !strings.Contains(stderr, "AZURE_SIGNING_PROFILE") {
		t.Errorf("only a secret: exit %d\n%s", code, stderr)
	}
}

func TestSign(t *testing.T) {
	const job = "ACTIONS_ID_TOKEN_REQUEST_URL=https://oidc.test/?a=1"
	for name, c := range map[string]struct {
		env   []string
		proof string
	}{
		"with a secret": {complete, "proof: s3cr3t&=x\n"},
		"as a job":      {append(without("AZURE_CLIENT_SECRET"), job, "ACTIONS_ID_TOKEN_REQUEST_TOKEN=job-secret"), "proof: job-token\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSigning(t, "a.exe", "b with space.msi")
			code, stdout, stderr, calls := s.run(t, c.env, s.files...)
			if code != 0 || stdout != strings.Join(s.files, "\n")+"\n" {
				t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
			}
			for _, want := range []string{
				"https://github.com/ebourg/jsign/releases/download/7.7/jsign-7.7.jar\n", "sum 61045bff112a523422fc0a8aa90b45c3606666608ad07b180809adc25dea4db1\n",
				"scope=https://codesigning.azure.net/.default", "https://login.microsoftonline.com/tenant-1/oauth2/v2.0/token\n", c.proof,
			} {
				if !strings.Contains(calls, want) {
					t.Errorf("no %q in\n%s", want, calls)
				}
			}
			n := 0
			for line := range strings.Lines(calls) {
				if strings.HasPrefix(line, "curl ") && (strings.Contains(line, "s3cr3t") || strings.Contains(line, "job-")) {
					t.Errorf("a secret on a command line: %s", line)
				}
				if !strings.HasPrefix(line, "java ") {
					continue
				}
				command, token, _ := strings.Cut(line, " token=")
				for _, want := range []string{
					"--storetype TRUSTEDSIGNING", "--keystore https://eus.codesigning.azure.net", "--storepass env:JSIGN_TOKEN", "--alias account-1/profile-1", "--name Kudurru Agent",
					"--url https://kudurru.io", "--tsaurl http://timestamp.acs.microsoft.com/", "--tsmode RFC3161", "--replace " + s.files[n],
				} {
					if !strings.Contains(command, want) {
						t.Errorf("no %q in %s", want, command)
					}
				}
				if strings.Contains(command, "azure-token") || token != "azure-token\n" {
					t.Errorf("the token: %s", line)
				}
				n++
			}
			if n != 2 {
				t.Errorf("%d files were signed", n)
			}
		})
	}
}

func TestSignFails(t *testing.T) {
	for name, c := range map[string]struct{ env, says string }{
		"jsign has another checksum": {"REALSUM=1", "checksum"},
		"Azure says no":              {"REFUSED=1", "no token"},
		"jsign says no":              {"BROKEN=1", "was not signed"},
		"an endpoint without TLS":    {"AZURE_SIGNING_ENDPOINT=http://eus.codesigning.azure.net", "AZURE_SIGNING_ENDPOINT"},
		"a tenant with a path":       {"AZURE_TENANT_ID=a/b", "AZURE_TENANT_ID"},
	} {
		s := newSigning(t, "a.exe")
		code, stdout, stderr, calls := s.run(t, append(slices.Clone(complete), c.env), s.files...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, c.says) {
			t.Errorf("%s: exit %d\n%s%s", name, code, stdout, stderr)
		}
		if name != "jsign says no" && strings.Contains(calls, "java ") {
			t.Errorf("%s: jsign was started", name)
		}
	}
	s := newSigning(t, "a.exe", "a.txt")
	for name, c := range map[string]struct {
		files []string
		code  int
	}{
		"no file": {nil, 2}, "an option": {[]string{"--help"}, 2}, "another kind": {s.files, 2}, "a missing file": {[]string{s.files[0], filepath.Join(s.dir, "b.msi")}, 1},
	} {
		if code, _, stderr, _ := s.run(t, nil, c.files...); code != c.code {
			t.Errorf("%s: exit %d, want %d\n%s", name, code, c.code, stderr)
		}
		if got := names(t, s.dir); got != "a.exe a.txt" {
			t.Errorf("%s: %s", name, got)
		}
	}
}
