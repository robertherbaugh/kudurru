package dnsserver

import (
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/dnsserver/proxyproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
)

// TestReplyComesFromTheQueriedAddress: a wildcard listener answers from the
// address the client asked, such as a VIP, and not from the one the kernel
// prefers. Each client socket is connected, so it ignores any other source.
func TestReplyComesFromTheQueriedAddress(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs the whole of 127.0.0.0/8 on the loopback interface")
	}
	const client, server = "127.0.0.3", "127.0.0.2"
	keys, _ := NewStaticKeyring()
	wire, err := query("source.example.").Pack()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name              string
		captured, proxied bool
	}{
		{name: "plain"},
		{name: "captured", captured: true},
		{name: "proxied", proxied: true},
		{name: "captured and proxied", captured: true, proxied: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			options := fixtureOpts{
				specs:  []Spec{{Protocol: ProtoUDP, Address: "0.0.0.0:0"}, {Protocol: ProtoDoQ, Address: "0.0.0.0:0"}},
				stages: []pipeline.Stage{&ingress.Stage{}, localAnswer{}},
			}
			if c.captured {
				options.handler = fixedTransportCapture(keys)
			}
			if c.proxied {
				options.proxy = mustPolicy(t, []string{client + "/32"}, proxySecret)
			}
			f := startFixture(t, options)
			at := func(p Protocol) string {
				_, port, err := net.SplitHostPort(f.addr(p))
				if err != nil {
					t.Fatal(err)
				}
				return net.JoinHostPort(server, port)
			}
			payload := wire
			if c.proxied {
				payload = append(ppHeader(t, proxyproto.TransportDatagram, at(ProtoUDP), secretTLV(proxySecret)), wire...)
			}
			resp, err := udpFrom(t, client, at(ProtoUDP), payload, 2*time.Second)
			if err != nil {
				t.Fatalf("UDP: %v", err)
			}
			checkA(t, resp)

			conn, err := doqDial(t, at(ProtoDoQ), &tlsPool{f.cert})
			if err != nil {
				t.Fatalf("DoQ: %v", err)
			}
			defer closeQUIC(conn)
			m := query("source.example.")
			m.Id = 0 // RFC 9250 section 4.2.1
			if resp, err = doqExchange(conn, m); err != nil {
				t.Fatalf("DoQ: %v", err)
			}
			checkA(t, resp)
		})
	}
}
