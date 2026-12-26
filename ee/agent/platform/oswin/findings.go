package oswin

import (
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The findings of Windows, as sentences for the person at the laptop. Names of programs
// have been cleaned before.

func portBusy(names []string, elsewhere bool) platform.Finding {
	f := platform.Finding{Code: platform.FindingPort53Busy, Severity: platform.SeverityWarning}
	who := "another program"
	if len(names) > 0 {
		who = strings.Join(names, " and ")
		f.Program = names[0]
	}
	if elsewhere {
		f.Message = "Port 53 of this computer is in use by " + who + ". The agent works at another address."
		return f
	}
	f.Severity = platform.SeverityError
	f.Message = "Port 53 of this computer is in use by " + who + ", so the agent cannot answer DNS queries."
	f.Fix = "Close or remove that program, or tell it to use another port."
	return f
}

func foreignOwner(title string) platform.Finding {
	f := platform.Finding{
		Code: platform.FindingNRPTForeignCatchall, Severity: platform.SeverityError, Program: title,
		Message: "A name resolution rule of another program sends all names to its own DNS server.",
		Fix:     "Ask whoever manages this computer to remove the rule for all names (Name Resolution Policy Table). The agent never overwrites it.",
	}
	if title != "" {
		f.Message = "The name resolution rule \"" + title + "\" sends all names to its own DNS server."
	}
	return f
}

func strictUnavailable() platform.Finding {
	return platform.Finding{
		Code: platform.FindingStrictUnavailable, Severity: platform.SeverityWarning,
		Message: "The filters of Windows cannot be set, so other programs can still ask other DNS servers.",
		Fix:     "Check that the service \"Base Filtering Engine\" is running.",
	}
}

func stubCutOff() platform.Finding {
	return platform.Finding{
		Code: platform.FindingLoopbackBlocked, Severity: platform.SeverityError,
		Message: "A filter, usually of a VPN or a firewall, keeps DNS queries from reaching the agent.",
		Fix:     "Allow DNS (port 53) to addresses that begin with 127 in that program.",
	}
}
