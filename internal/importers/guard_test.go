package importers

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// What a kudurru node refuses to read for a user of its API, and what it does not.
func TestPreviewFromNodeRefusesLocalAddresses(t *testing.T) {
	var connections atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			connections.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	_, open, _ := net.SplitHostPort(srv.Listener.Addr().String())
	unused, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, closed, _ := net.SplitHostPort(unused.Addr().String())
	_ = unused.Close()

	// source.example resolves to loopback, as after a DNS rebinding.
	resolver, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	names := &dns.Server{PacketConn: resolver, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		if q.Question[0].Qtype == dns.TypeA {
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.IPv4(127, 0, 0, 1)}}
		}
		_ = w.WriteMsg(m)
	})}
	go func() { _ = names.ActivateAndServe() }()
	system := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "udp", resolver.LocalAddr().String())
	}}
	defer func() { net.DefaultResolver = system; _ = names.Shutdown() }()

	for source, command := range map[string]string{"pihole": "kudurru import pihole", "technitium": "kudurru import technitium"} {
		var messages []string
		for _, host := range []string{"127.0.0.1", "localhost", "[::1]", "[::ffff:127.0.0.1]", "0.0.0.0", "169.254.169.254", "source.example"} {
			for _, port := range []string{open, closed} {
				_, err := PreviewFromNode(t.Context(), MigrationRequest{Source: source, URL: "http://" + host + ":" + port, Credential: "secret-marker"})
				if err == nil {
					t.Fatalf("%s: %s was read", source, host)
				}
				messages = append(messages, err.Error())
			}
		}
		for _, m := range messages {
			if m != messages[0] || !strings.Contains(m, command) || strings.Contains(m, "allowLocalListURLs") || strings.Contains(m, "secret-marker") {
				t.Errorf("%s: %q", source, m)
			}
		}
	}
	if n := connections.Load(); n != 0 {
		t.Errorf("the source got %d connections", n)
	}

	// The CLI reads the same source.
	if _, err := Preview(t.Context(), MigrationRequest{Source: "technitium", URL: srv.URL, Credential: "x"}); err == nil || !strings.Contains(err.Error(), "HTTP 418") || connections.Load() == 0 {
		t.Errorf("unguarded: %v, %d connections", err, connections.Load())
	}
}

// Most sources are in a private network. Nothing has to answer there: the guard
// has its own error, and every other failure means that the dial went out.
func TestPreviewFromNodePermitsPrivateNetworks(t *testing.T) {
	for _, host := range []string{"10.255.255.1", "172.31.255.254", "192.168.255.254", "[fd12:3456::1]"} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		_, err := PreviewFromNode(ctx, MigrationRequest{Source: "pihole", URL: "http://" + host + ":9", Credential: "x"})
		cancel()
		if err != nil && !strings.Contains(err.Error(), "connection failed") {
			t.Errorf("%s: %v", host, err)
		}
	}
}
