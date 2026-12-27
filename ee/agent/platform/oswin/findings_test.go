package oswin

import (
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func TestFindings(t *testing.T) {
	for name, c := range map[string]struct {
		f                       platform.Finding
		code, program, contains string
		severity                platform.Severity
		fix                     bool
	}{
		"another address":   {portBusy([]string{"Internet Connection Sharing"}, true), platform.FindingPort53Busy, "Internet Connection Sharing", "by Internet Connection Sharing. The agent works", platform.SeverityWarning, false},
		"no address":        {portBusy([]string{"A", "B"}, false), platform.FindingPort53Busy, "A", "by A and B, so", platform.SeverityError, true},
		"an unknown one":    {portBusy(nil, false), platform.FindingPort53Busy, "", "by another program, so", platform.SeverityError, true},
		"a foreign rule":    {foreignOwner("Corporate DNS"), platform.FindingNRPTForeignCatchall, "Corporate DNS", "\"Corporate DNS\"", platform.SeverityError, true},
		"without a name":    {foreignOwner(""), platform.FindingNRPTForeignCatchall, "", "another program", platform.SeverityError, true},
		"no strict mode":    {strictUnavailable(), platform.FindingStrictUnavailable, "", "filters", platform.SeverityWarning, true},
		"the stub is alone": {stubCutOff(), platform.FindingLoopbackBlocked, "", "filter", platform.SeverityError, true},
	} {
		if c.f.Code != c.code || c.f.Program != c.program || c.f.Severity != c.severity || !strings.Contains(c.f.Message, c.contains) || (c.f.Fix != "") != c.fix {
			t.Errorf("%s: %+v", name, c.f)
		}
		if !strings.HasSuffix(c.f.Message, ".") || c.fix && !strings.HasSuffix(c.f.Fix, ".") {
			t.Errorf("%s: no complete sentence: %+v", name, c.f)
		}
	}
}
