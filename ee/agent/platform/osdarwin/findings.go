package osdarwin

import (
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The findings of macOS, as sentences for the person at the Mac. Names of programs have
// been cleaned before.

func portBusy(names []string) platform.Finding {
	f := platform.Finding{Code: platform.FindingPort53Busy, Severity: platform.SeverityError, Fix: "Close or remove that program, or tell it to use another port."}
	who := "another program"
	if len(names) > 0 {
		who, f.Program = strings.Join(names, " and "), names[0]
	}
	f.Message = "Port 53 of this Mac is in use by " + who + ", so the agent cannot answer DNS queries."
	return f
}

func strictUnavailable() platform.Finding {
	return platform.Finding{
		Code: platform.FindingStrictUnavailable, Severity: platform.SeverityWarning,
		Message: "The preview for macOS cannot keep other programs from asking other DNS servers.",
	}
}
