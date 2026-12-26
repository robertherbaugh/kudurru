package oslinux

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func TestMachineID(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	if got, err := machineID(strings.ToUpper(id) + "\n"); err != nil || got != id {
		t.Errorf("%q, %v", got, err)
	}
	for _, bad := range []string{"", "uninitialized\n", id[1:], id + "0", strings.Repeat("0", 32), strings.Repeat("g", 32)} {
		if got, err := machineID(bad); err == nil {
			t.Errorf("%q is taken as %q", bad, got)
		}
	}
}

func TestOSVersion(t *testing.T) {
	for in, want := range map[string]string{
		"NAME=\"Debian GNU/Linux\"\nID=debian\nVERSION_ID=\"13\"\n": "debian 13",
		"ID='arch'\n":                    "arch",
		"":                               "linux",
		"ID=\x1b[31mred\nVERSION_ID=é1":  "[31mred 1",
		"ID=" + strings.Repeat("x", 100): strings.Repeat("x", 64),
		"ID=" + strings.Repeat("x", 63) + "\nVERSION_ID=1": strings.Repeat("x", 63),
	} {
		if got := osVersion(in); got != want {
			t.Errorf("%q gives %q, not %q", in, got, want)
		}
	}
}

func TestSocketsOn53(t *testing.T) {
	if !nativeIsLittle {
		t.Skip("the table below is that of a little-endian machine")
	}
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 111 2 0 0
   1: 3500007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 222 2 0 0
   2: 3700007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 333 2 0 0
   3: 00000000:0036 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 444 2 0 0
   4: 00000000000000000000000000000000:0035 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000 0 0 555 2 0 0
   5: zz:0035 x x x x x x x 666
`
	if got := socketsOn53(table, []netip.Addr{netip.MustParseAddr("127.0.0.55")}); !slices.Equal(got, []string{"111", "333", "555"}) {
		t.Errorf("got %q", got)
	}
}

// TestSentences: a finding is a sentence for a person, says what to do where something can
// be done, and has no word that only a developer knows.
func TestSentences(t *testing.T) {
	for _, f := range []platform.Finding{
		portBusy(""), portBusy("dnsmasq"), loopbackBlocked(), fight(""), fight("dhcpcd"), networkdDomains([]string{"eth0"}), networkdHolds(),
		resolvedCatchall(), tunnelMissing(), opensInCrash(), strictUnavailable(), vpnCatchall("wg0"), containers(),
	} {
		if f.Code == "" || f.Severity == "" || !strings.HasSuffix(f.Message, ".") || f.Fix != "" && !strings.HasSuffix(f.Fix, ".") {
			t.Errorf("%+v", f)
		}
		if f.Severity != "info" && f.Fix == "" {
			t.Errorf("%s says no fix", f.Code)
		}
	}
	if !hasContainers([]kernelLink{{name: "eth0"}, {name: "docker0"}}) || hasContainers([]kernelLink{{name: "eth0"}}) {
		t.Error("containers are not recognized")
	}
}
