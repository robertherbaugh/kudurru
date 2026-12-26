package oswin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/windows/registry"
)

// A temporary experiment: which rules does the DNS client use after which change?

var expStart = time.Now()

func say(format string, a ...any) {
	fmt.Printf("%7.2f  %s\n", time.Since(expStart).Seconds(), fmt.Sprintf(format, a...))
}

var expN int

// who tells who answers a name that nobody has asked for before.
func who() string {
	expN++
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	begin := time.Now()
	got, err := net.DefaultResolver.LookupHost(ctx, fmt.Sprintf("exp-%d-%d.example.com", os.Getpid(), expN))
	var d *net.DNSError
	switch {
	case err == nil && len(got) == 1 && got[0] == "192.0.2.77":
		return "AGENT"
	case err == nil:
		return "network " + strings.Join(got, ",")
	case errors.As(err, &d) && d.IsNotFound:
		return "NETWORK"
	default:
		return fmt.Sprintf("BROKEN (%.1fs) %v", time.Since(begin).Seconds(), err)
	}
}

// measure prints each change of the answer, and returns when want has come and stayed.
func measure(what, want string, limit time.Duration) bool {
	say("-- %s: expect %s", what, want)
	begin, last, since := time.Now(), "", time.Now()
	for time.Since(begin) < limit {
		now := who()
		key, _, _ := strings.Cut(now, " (")
		if key != last {
			say("   after %.2fs: %s", time.Since(begin).Seconds(), now)
			last, since = key, time.Now()
		}
		if last == want && time.Since(since) > 5*time.Second {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	say("   NOT %s within %s", want, limit)
	return false
}

func show(name string, args ...string) {
	out, err := exec.Command(name, args...).CombinedOutput()
	say("$ %s %s (%v)\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
}

func table_() {
	show("reg", "query", `HKLM\`+keyLocalRules, "/s")
	show("reg", "query", `HKLM\`+keyGroupRules, "/s")
	show("powershell", "-NoProfile", "-Command", "Get-DnsClientNrptPolicy -Effective | Format-List Namespace,NameServers")
}

func other(place, name, servers string) {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, place+`\{0A8C64C4-0B9F-4B4B-8E59-3E0C6B0C1111}`, registry.ALL_ACCESS)
	if err != nil {
		panic(err)
	}
	if err := errors.Join(k.SetDWordValue("Version", 2), k.SetStringsValue("Name", []string{name}), k.SetStringValue("GenericDNSServers", servers),
		k.SetDWordValue("ConfigOptions", 8), k.SetStringValue("DisplayName", "Corporate DNS"), k.Close()); err != nil {
		panic(err)
	}
}

func noOther(place string) {
	_ = registry.DeleteKey(registry.LOCAL_MACHINE, place+`\{0A8C64C4-0B9F-4B4B-8E59-3E0C6B0C1111}`)
}

func TestExperiment(t *testing.T) {
	pc, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp4", "127.0.0.55:53")
	if err != nil {
		t.Fatal(err)
	}
	s := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg)
		r.SetReply(q)
		if q.Question[0].Qtype == dns.TypeA {
			rr, _ := dns.NewRR(q.Question[0].Name + " 1 IN A 192.0.2.77")
			r.Answer = append(r.Answer, rr)
		}
		_ = w.WriteMsg(r)
	})}
	go func() { _ = s.ActivateAndServe() }()

	x := &table{reg: machineHive(), journal: journalIn(t.TempDir())}
	stub := netip.MustParseAddr("127.0.0.55")
	steer := func() { say("steer: %v", x.steer(stub, false)) }
	release := func() { say("release: %v", x.release()) }
	const long = 90 * time.Second
	measure("the start", "NETWORK", long)
	switch os.Getenv("EXP") {
	case "local": // only the place of the machine
		for range 3 {
			steer()
			measure("steered", "AGENT", long)
			release()
			if !measure("released", "NETWORK", long) {
				table_()
			}
		}
	case "group": // the place of the group policy holds another rule all the time
		other(keyGroupRules, ".corp.example", "192.0.2.53")
		for range 3 {
			steer()
			if !measure("steered", "AGENT", long) {
				table_()
			}
			release()
			if !measure("released", "NETWORK", long) {
				table_()
			}
		}
	case "empty": // the place of the group policy is there, and empty
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, keyGroupRules, registry.ALL_ACCESS)
		say("an empty place: %v", errors.Join(err, k.Close()))
		for range 3 {
			steer()
			if !measure("steered", "AGENT", long) {
				table_()
			}
			release()
			if !measure("released", "NETWORK", long) {
				table_()
			}
		}
	case "story", "story-slow": // what the system test did
		steer()
		measure("steered", "AGENT", long)
		other(keyGroupRules, ".corp.example", "192.0.2.53")
		steer()
		measure("steered beside a rule of the group policy", "AGENT", long)
		noOther(keyGroupRules)
		steer()
		measure("without that rule", "AGENT", long)
		other(keyGroupRules, ".", "192.0.2.53")
		say("a foreign rule for all names")
		steer()
		say("%s", who())
		noOther(keyGroupRules)
		steer()
		if os.Getenv("EXP") == "story-slow" {
			measure("steered again", "AGENT", 2*long)
			time.Sleep(time.Minute)
		} else {
			say("%s", who())
		}
		release()
		if !measure("released", "NETWORK", long) {
			table_()
		}
	}
	if measure("the end", "NETWORK", 20*time.Second) {
		return
	}
	for _, cure := range []struct {
		name string
		f    func() error
	}{
		{"flush", flush},
		{"paramchange", readRules},
		{"paramchange and flush", func() error { return errors.Join(readRules(), flush()) }},
		{"refresh of the policy", func() error { return tellClient(policy) }},
		{"without an empty place", func() error { return errors.Join(machineHive().removeEmpty(policy), tellClient(policy)) }},
		{"gpupdate", func() error { show("gpupdate", "/target:computer", "/force"); return nil }},
		{"a rule for something else, and gone", func() error {
			other(keyGroupRules, ".corp.example", "192.0.2.53")
			a := tellClient(policy)
			time.Sleep(3 * time.Second)
			noOther(keyGroupRules)
			return errors.Join(a, machineHive().removeEmpty(policy), tellClient(policy))
		}},
	} {
		say("cure %q: %v", cure.name, cure.f())
		if measure(cure.name, "NETWORK", 40*time.Second) {
			say("CURED by %q", cure.name)
			return
		}
		table_()
	}
}
