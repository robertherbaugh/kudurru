package platform

// Finding is one result of the diagnosis: something that keeps DNS from being steered or
// is worth knowing. Message and Fix are complete sentences for the person at the laptop
// and hold no query name and no Wi-Fi name.
type Finding struct {
	// Code is stable, for programs and for support.
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
	// Fix says what to do; empty when nothing can be done.
	Fix string `json:"fix,omitempty"`
	// Program is the program that is the cause, as its user knows it, when that is known.
	// The state "bypassed" names it (11.3).
	Program string `json:"program,omitempty"`
}

// Severity is how much a finding matters.
type Severity string

// The severities.
const (
	SeverityInfo    Severity = "info"    // worth knowing
	SeverityWarning Severity = "warning" // protection has a hole
	SeverityError   Severity = "error"   // there is no protection
)

// The codes of findings that this version knows. An adapter adds its own here, so that
// the list stays in one place.
const (
	// FindingPort53Busy: another program listens on the address of the stub.
	FindingPort53Busy = "port53_busy"
	// FindingNRPTForeignCatchall: a rule of a management system claims every name on
	// Windows. It is never overwritten.
	FindingNRPTForeignCatchall = "nrpt_foreign_catchall"
	// FindingLoopbackBlocked: a filter, usually of a VPN, cuts off the stub.
	FindingLoopbackBlocked = "loopback_blocked"
	// FindingVPNCatchall: a VPN claims every name. The server is used all the same.
	FindingVPNCatchall = "vpn_catchall"
	// FindingNetworkdDomains: systemd-networkd owns a link with a domain that takes
	// names away from the stub.
	FindingNetworkdDomains = "networkd_domains"
	// FindingResolvconfFight: another program keeps rewriting /etc/resolv.conf.
	FindingResolvconfFight = "resolvconf_fight"
	// FindingResolvedCatchall: the settings of systemd-resolved send every name to servers of
	// their own as well.
	FindingResolvedCatchall = "resolved_catchall"
	// FindingTunnelMissing: systemd-resolved cannot be steered, because this machine has no
	// /dev/net/tun; only programs that read /etc/resolv.conf reach the stub.
	FindingTunnelMissing = "tunnel_missing"
	// FindingOpensInCrash: a closed group has no link that outlasts a crash of the agent.
	FindingOpensInCrash = "opens_in_crash"
	// FindingContainers: containers and virtual machines keep the network's DNS.
	FindingContainers = "containers"
	// FindingStrictUnavailable: Target.Strict cannot be set up on this machine.
	FindingStrictUnavailable = "strict_unavailable"
	// FindingCrashLoop: the agent crashed 5 times within 3 minutes.
	FindingCrashLoop = "crash_loop"
	// FindingClonedDisk: the state came from another machine; its credential is not
	// used (11.8).
	FindingClonedDisk = "cloned_disk"
	// FindingPolicyReadable: other users can read the managed policy file, which may
	// hold an enrollment token (11.10, rule 10).
	FindingPolicyReadable = "policy_readable"
	// FindingPolicyRefused: the managed policy file is not used, because its owner or its
	// rights would let a user write it, or because it is no valid policy.
	FindingPolicyRefused = "policy_refused"
)

// The codes of findings of the core itself.
const (
	// FindingState: the state of the agent and its reason; always the first one.
	FindingState = "state"
	// FindingSteering: names of the system do not reach the stub.
	FindingSteering = "steering"
	// FindingNoNetwork and FindingNoNetworkDNS: no link, or none with a DNS server.
	FindingNoNetwork    = "no_network"
	FindingNoNetworkDNS = "no_network_dns"
	// FindingEndpoint: one endpoint of the server did not answer as it should.
	FindingEndpoint = "endpoint"
	// FindingConfigOld and FindingConfigUnsupported: the settings of the server could
	// not be refreshed, or this agent does not understand them.
	FindingConfigOld         = "config_old"
	FindingConfigUnsupported = "config_unsupported"
	// FindingConfigLost: the files with the settings cannot be read; the group counts as a
	// closed one until the server has sent them again.
	FindingConfigLost = "config_lost"
	// FindingClock: the clock of this machine differs from the server's.
	FindingClock = "clock_wrong"
	// FindingEnrollment: the last enrollment ended without a device.
	FindingEnrollment = "enrollment"
	// FindingBrowserDNS: a browser is set to use a DNS server of its own.
	FindingBrowserDNS = "browser_dns"
)
