package license_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/license"
)

// TestEveryFeatureIsDocumented finds the places that list the licensed features and forgot a
// new one: the license terms, the pages for administrators and buyers, the website and the
// License page of the dashboard, and the list of directories in ee/.
func TestEveryFeatureIsDocumented(t *testing.T) {
	const (
		terms, architecture, enterprise, guide, website, dashboard, code = "LICENSING.md", "dev-docs/architecture/licensing.md", "docs/enterprise.md",
			"docs/guide/dashboard/license.md", "website/src/content.ts", "dashboard/src/lib/license.ts", "ee/README.md"
	)
	// The words by which each place names a feature, in the order terms and architecture,
	// enterprise, guide, website.
	words := map[license.Feature][4]string{
		license.FeatureOIDC:         {"ee/oidc", "OIDC single sign-on", "| Single sign-on, audit log, access requests |", "OIDC"},
		license.FeatureRBAC:         {"ee/rbac", "role bindings", "| Roles other than the first administrator |", "ole-based access control"},
		license.FeatureAudit:        {"ee/auditstore", "| Audit trail |", "| Single sign-on, audit log, access requests |", "An audit trail you can export"},
		license.FeatureLongTerm:     {"ee/longterm", "| Long-term statistics |", "| Statistics older than 24 hours |", "Statistics beyond 24 hours"},
		license.FeatureRequests:     {"Unblock requests", "| Unblock requests |", "| Single sign-on, audit log, access requests |", "nblock requests"},
		license.FeatureEdge:         {"ee/edge", "| Edge and virtual IP |", "| The dnsdist and keepalived edge, integrations |", "An edge with a floating IP"},
		license.FeatureIntegrations: {"ee/integration", "| Integrations |", "| The dnsdist and keepalived edge, integrations |", "DNS records from Kubernetes"},
		license.FeatureBranding:     {"ee/branding", "| Custom branding |", "| Custom branding |", "Your own name, logo and colors"},
		license.FeatureDevices:      {"ee/devices", "| Managed devices |", "| [Managed devices](", "Managed devices"},
	}
	text := map[string]string{}
	for _, file := range []string{terms, architecture, enterprise, guide, website, dashboard, code} {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		text[file] = string(b)
	}
	for _, f := range license.Features() {
		w, ok := words[f]
		if !ok {
			t.Errorf("this test does not know how the documents name the feature %q", f)
			continue
		}
		for file, want := range map[string]string{
			terms: w[0], architecture: w[0], enterprise: w[1], guide: w[2], website: w[3], dashboard: "key: '" + string(f) + "'", code: "`" + string(f) + "`",
		} {
			if !strings.Contains(text[file], want) {
				t.Errorf("%s does not say %q, by which it lists the feature %q", file, want, f)
			}
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^\s+key: '(\w+)',$`).FindAllStringSubmatch(text[dashboard], -1) {
		if !slices.Contains(license.Features(), license.Feature(m[1])) {
			t.Errorf("%s lists the feature %q, which does not exist", dashboard, m[1])
		}
	}
}
