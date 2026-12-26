package oslinux

import "strconv"

// mark is on every packet that the agent sends itself, so that strict mode tells it from
// other programs.
const mark = 0x6b64

// The packet filter of strict mode: fixed text, nothing foreign is in it. The first two
// lines make the whole one transaction that also replaces an older table.
const (
	nftDelete = "add table inet kudurru_agent\ndelete table inet kudurru_agent\n"
)

var nftRules = nftDelete + `table inet kudurru_agent {
	chain output {
		type filter hook output priority filter; policy accept;
		oifname "lo" accept
		meta mark ` + strconv.Itoa(mark) + ` accept
		tcp dport { 53, 853 } reject with tcp reset
		udp dport { 53, 853 } reject with icmpx port-unreachable
	}
}
`
