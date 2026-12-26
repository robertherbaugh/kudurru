package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	clockWarning = 5 * time.Minute
	fixUpdate    = "Update the agent."
)

// Diagnose looks at everything from the service to the server, in the order in which a
// query passes it, and adds what the system knows. It resolves nothing for the user and
// changes nothing.
func (a *Agent) Diagnose(ctx context.Context) []platform.Finding {
	system := a.os.Findings(ctx)
	a.mu.Lock()
	attached := a.attached
	a.mu.Unlock()
	missed := attached && !a.arrives(ctx)

	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	out := []platform.Finding{a.stateFinding()}
	add := func(code string, s platform.Severity, message, fix string) {
		out = append(out, platform.Finding{Code: code, Severity: s, Message: message, Fix: fix})
	}
	if a.mem.EnrollError != "" {
		add(platform.FindingEnrollment, platform.SeverityWarning, "The last enrollment: "+a.mem.EnrollError, "")
	}
	if a.cloned {
		add(platform.FindingClonedDisk, platform.SeverityError, saidMoved, "Enroll this computer with a new link.")
	}
	switch a.problem {
	case store.Readable:
		add(platform.FindingPolicyReadable, platform.SeverityWarning, "Every user can read the managed policy, which may hold an enrollment token.", "Set the mode of the file to 0600.")
	case store.Untrusted:
		add(platform.FindingPolicyRefused, platform.SeverityError, "The managed policy is not used: it does not belong to root, other users can change it, or it is a link.", "Correct its owner and its mode.")
	case store.Invalid:
		add(platform.FindingPolicyRefused, platform.SeverityError, "The managed policy is not used: its content is not valid.", "Correct the policy in the management system.")
	}
	if a.crashLoop {
		add(platform.FindingCrashLoop, platform.SeverityError, "The agent stopped 5 times within 3 minutes, so it leaves DNS alone for a while.", "Send a diagnosis bundle to the administrator of your server.")
	}
	out = append(out, a.steeringFindings(system, missed)...)
	switch {
	case len(a.network.Links) == 0:
		add(platform.FindingNoNetwork, platform.SeverityError, "This computer has no network.", "Connect it to a network.")
	case !a.hasDNS():
		add(platform.FindingNoNetworkDNS, platform.SeverityWarning, "This network has no DNS server of its own.", "")
	}
	out = append(out, a.endpointFindings()...)
	if a.configLost() {
		add(platform.FindingConfigLost, platform.SeverityError, "The settings of this agent are damaged or missing, so it blocks names until your server has sent them again.", "Connect this computer to a network from which your server can be reached.")
	}
	if a.id != nil && a.cfg != nil {
		switch {
		case errors.Is(a.configErr, errAgentOld):
			add(platform.FindingConfigUnsupported, platform.SeverityWarning, "The server has settings that this agent does not understand; the last good ones stay in use.", fixUpdate)
		case a.configErr != nil:
			add(platform.FindingConfigUnsupported, platform.SeverityWarning, "The new settings of the server are not valid; the last good ones stay in use.", "Tell the administrator of your server.")
		case a.up != nil && !a.configAt.IsZero() && now.Sub(a.configAt) > 2*a.refreshEvery()+configRetry:
			add(platform.FindingConfigOld, platform.SeverityWarning, "The settings of the server could not be refreshed for "+roughly(now.Sub(a.configAt))+".", "Tell the administrator of your server.")
		}
	}
	if a.skew.Abs() > clockWarning {
		add(platform.FindingClock, platform.SeverityWarning, "The clock of this computer is wrong by about "+roughly(a.skew.Abs())+".", "Set the time, or turn on automatic time.")
	}
	for _, f := range system {
		if !slices.ContainsFunc(out, func(o platform.Finding) bool { return o.Code == f.Code }) {
			out = append(out, f)
		}
	}
	for i := range out {
		out[i].Message, out[i].Fix = ipc.PlainText(out[i].Message, maxMessageText, false), ipc.PlainText(out[i].Fix, maxMessageText, false)
		out[i].Program = ipc.PlainText(out[i].Program, maxNodeText, false)
	}
	return out
}

func roughly(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", d/(24*time.Hour))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", d/time.Hour)
	default:
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
}

func (a *Agent) stateFinding() platform.Finding {
	f := platform.Finding{Code: platform.FindingState, Severity: platform.SeverityWarning, Message: a.sentence(a.shown)}
	switch a.shown.state {
	case ipc.StateProtected, ipc.StateTrusted, ipc.StateStarting:
		f.Severity = platform.SeverityInfo
	case ipc.StateUnenrolled, ipc.StateRevoked:
		f.Severity, f.Fix = platform.SeverityError, "Ask for an enrollment link, then run \"kudurru-agent enroll -\" and paste it."
	case ipc.StateBlocked, ipc.StateBypassed:
		f.Severity = platform.SeverityError
	case ipc.StatePortal:
		f.Fix = "Open any page in your browser and sign in."
	case ipc.StatePaused:
		f.Fix = "To end the pause, run \"kudurru-agent resume\"."
	default:
	}
	return f
}

// steeringFindings says why queries do not arrive. The findings of the system come first
// when there are some, because they name the program.
func (a *Agent) steeringFindings(system []platform.Finding, missed bool) []platform.Finding {
	if a.id == nil || !a.id.Proven || !a.decision.Steer || !missed && !a.listenFail && a.steerErr == nil {
		return nil
	}
	var out []platform.Finding
	for _, f := range system {
		if f.Severity == platform.SeverityError {
			out = append(out, f)
		}
	}
	if len(out) > 0 {
		return out
	}
	f := platform.Finding{Code: platform.FindingSteering, Severity: platform.SeverityError}
	switch {
	case a.listenFail:
		f.Code, f.Message, f.Fix = platform.FindingPort53Busy, "Another program uses the DNS port of this computer.", "End the other DNS program, then run \"kudurru-agent doctor\" again."
	case errors.Is(a.steerErr, errJournal):
		f.Message, f.Fix = "The agent cannot read its list of changes to this computer, so it changes nothing more.", "Send a diagnosis bundle to the administrator of your server."
	case a.steerErr != nil:
		f.Message, f.Fix = "The DNS settings of this computer could not be changed.", "Look at the log of the agent for the reason."
	default:
		f.Message, f.Fix = "Queries of this computer do not arrive at the agent.", "End other DNS, VPN or security programs one by one, then run \"kudurru-agent doctor\" again."
	}
	return append(out, f)
}

// endpointFindings has a line for each endpoint that was tried on this network, also for
// one that works: after an enrollment they are the test of the server's addresses.
func (a *Agent) endpointFindings() []platform.Finding {
	var out []platform.Finding
	lan, home := a.onlyLAN()
	for _, t := range a.attempts {
		where := t.ID
		if u, err := url.Parse(t.DNS); err == nil {
			where += ", " + u.Host
		}
		if t.err == nil {
			out = append(out, platform.Finding{Code: platform.FindingEndpoint, Severity: platform.SeverityInfo, Message: "The server's address (" + where + ") works."})
			continue
		}
		f := platform.Finding{Code: platform.FindingEndpoint, Severity: platform.SeverityWarning}
		if a.up != nil {
			f.Severity = platform.SeverityInfo // another one works
		}
		what, fix, r := "", "", endpointReason(t.err)
		switch r {
		case deviceproto.EndpointResolveFailed:
			what, fix = "its name has no address here", "Ask the administrator of your server to check its name."
		case deviceproto.EndpointTimeout:
			what, fix = "it did not answer in time", "Check that the server runs and that its port is open."
		case deviceproto.EndpointRefused:
			what, fix = "nothing listens there", "Check that the server runs and that its port is open."
		case deviceproto.EndpointPinMismatch:
			what, fix = "another server answered, with another key", "If you reinstalled the server or replaced its key, use a new enrollment link with \"kudurru-agent enroll - --replace\"."
		case deviceproto.EndpointBadCertificate:
			what, fix = "its certificate is not valid", "Renew the certificate of the server, and check the clock of this computer."
		case deviceproto.EndpointWrongServer:
			what, fix = "another kudurru answered", "Use a new enrollment link."
		case deviceproto.EndpointDenied:
			what, fix = "it refused this computer", "Ask the administrator of your server."
		case deviceproto.EndpointUnavailable:
			what, fix = "it is not ready", "Wait a minute, then try again."
		case deviceproto.EndpointCredentialIgnored:
			what, fix = "it did not look at the credential of this computer", "Ask the administrator of your server to turn on devices for this address."
		default:
			what, fix = "its answer was not the one of a kudurru server", "Check the address and any proxy in front of the server."
		}
		if a.up != nil && (r == deviceproto.EndpointTimeout || r == deviceproto.EndpointRefused || r == deviceproto.EndpointResolveFailed) {
			switch t.Scope {
			case deviceproto.ScopePublic:
				fix = "This is normal at home with many routers. To test it, use another network, such as the hotspot of a phone, and run \"kudurru-agent doctor\"."
			case deviceproto.ScopeLAN:
				fix = "This is normal away from home."
			}
		}
		if lan && !home && r != deviceproto.EndpointDenied && r != deviceproto.EndpointUnavailable && r != deviceproto.EndpointCredentialIgnored {
			// Nothing at the server is wrong, and whoever answers here may be a stranger.
			fix = "Your server has no address for other networks. Its administrator can add one: https://docs.kudurru.io/guide/devices/away-from-home/"
		}
		f.Message, f.Fix = "The server's address ("+where+") cannot be used from here: "+what+".", fix
		out = append(out, f)
	}
	return out
}

// Bundle is the diagnosis bundle: a zip file with the findings, the status, the settings
// and the end of the log. It holds no credential, token, link, query name, Wi-Fi name or
// network identity, and it goes to the administrator who asked and nowhere else.
func (a *Agent) Bundle(ctx context.Context) ([]byte, error) {
	findings := a.Diagnose(ctx)
	status := a.Status()
	status.SignInURL, status.SignInCode = "", ""

	a.mu.Lock()
	type link struct {
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		Default   bool     `json:"default"`
		Resolvers []string `json:"resolvers"`
		Suffixes  []string `json:"suffixes"`
	}
	links := []link{}
	for _, l := range a.network.Links {
		n := link{Name: l.Name, Kind: l.Kind.String(), Default: l.Default, Resolvers: []string{}, Suffixes: append([]string{}, l.Suffixes...)}
		for _, r := range l.Resolvers {
			n.Resolvers = append(n.Resolvers, r.String())
		}
		links = append(links, n)
	}
	var cfg *deviceproto.Config
	if a.cfg != nil {
		c := *a.cfg
		if c.Policy.RemovalCodeHash != "" {
			c.Policy.RemovalCodeHash = "removed"
		}
		cfg = &c
	}
	type attempted struct {
		ID, Error string
		At        time.Time
	}
	attempts := []attempted{}
	for _, t := range a.attempts {
		one := attempted{ID: t.ID, At: t.at}
		if t.err != nil {
			one.Error = t.err.Error()
		}
		attempts = append(attempts, one)
	}
	memory := map[string]any{
		"agent": a.opts.Version, "go": runtime.Version(), "os": a.opts.GOOS, "arch": a.opts.GOARCH, "osVersion": a.facts.OSVersion,
		"decision": a.decision, "attempts": attempts, "gaps": a.mem.Gaps, "tamper": a.mem.Tamper, "addresses": a.mem.LastGood,
		"journal": len(a.store.Journal().Entries()), "nat64": a.nat64.String(), "configAt": a.configAt.Round(0), "stub": a.stubAt.String(),
	}
	a.mu.Unlock()

	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range []struct {
		name  string
		value any
	}{{"doctor.json", findings}, {"status.json", status}, {"config.json", cfg}, {"network.json", links}, {"agent.json", memory}} {
		b, err := json.Marshal(f.value, jsontext.WithIndent("  "), json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		if err := zipped(z, f.name, b); err != nil {
			return nil, err
		}
	}
	if err := zipped(z, "agent.log", a.opts.Log.Bytes()); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func zipped(z *zip.Writer, name string, content []byte) error {
	w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}
