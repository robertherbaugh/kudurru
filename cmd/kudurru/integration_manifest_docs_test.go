package main

import (
	"os"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/config"
)

// Every reason for which the Kubernetes host refuses an Integration has its
// own row in capabilities.md, and that row names the refused field. The store
// table in integrations.md marks the same field as refused.
func TestKubernetesIntegrationLimitsDocumented(t *testing.T) {
	// rows returns the table rows of one page that satisfy keep.
	rows := func(path string, keep func(row string) bool) []string {
		t.Helper()
		page, err := os.ReadFile("../../docs/deploy/" + path) //nolint:gosec // G304: both paths are test constants.
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for line := range strings.Lines(string(page)) {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "|") && keep(line) {
				out = append(out, line)
			}
		}
		return out
	}
	// names reports whether text names the spec field or a block that holds it.
	names := func(text, field string) bool {
		for field != "spec" && field != "" {
			if strings.Contains(text, "`"+field+"`") {
				return true
			}
			field = field[:max(strings.LastIndex(field, "."), 0)]
		}
		return false
	}
	refused := strings.Join(rows("integrations.md", func(row string) bool {
		return strings.HasSuffix(row, "| Refused |")
	}), "\n")
	requireReason := func(reason string) string {
		t.Helper()
		if reason == "" {
			return ""
		}
		found := rows("capabilities.md", func(row string) bool {
			return strings.HasPrefix(row, "| `"+reason+"` |")
		})
		if len(found) != 1 {
			t.Errorf("capabilities.md has %d rows for the Kubernetes refusal reason %q, want 1", len(found), reason)
			return ""
		}
		return found[0]
	}

	limits := 0
	manifests := integrationManifests("kube", "default", config.CredentialGrants{}, nil, kubeIntegrationLimits)
	for _, item := range manifests.Items {
		requireReason(item.Reason)
		for _, limit := range item.FieldLimits {
			limits++
			if row := requireReason(limit.Reason); row != "" && !names(row, limit.Field) {
				t.Errorf("the capabilities.md row for %q does not name the refused field %q", limit.Reason, limit.Field)
			}
			if !names(refused, limit.Field) {
				t.Errorf("no integrations.md row marks the field %q as refused on Kubernetes", limit.Field)
			}
		}
	}
	if limits == 0 {
		t.Fatal("the Kubernetes manifests list no refused field")
	}
	requireReason(reasonNamespaceNotAllowed)
}
