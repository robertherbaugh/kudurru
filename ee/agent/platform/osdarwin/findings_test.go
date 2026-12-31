package osdarwin

import (
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func TestFindings(t *testing.T) {
	if f := portBusy([]string{"dnsmasq", "named"}); f.Code != platform.FindingPort53Busy || f.Program != "dnsmasq" || !strings.Contains(f.Message, "by dnsmasq and named, so") || f.Fix == "" {
		t.Errorf("%+v", f)
	}
	if f := portBusy(nil); f.Program != "" || !strings.Contains(f.Message, "by another program, so") {
		t.Errorf("%+v", f)
	}
	if f := strictUnavailable(); f.Code != platform.FindingStrictUnavailable || !strings.HasSuffix(f.Message, ".") {
		t.Errorf("%+v", f)
	}
}
