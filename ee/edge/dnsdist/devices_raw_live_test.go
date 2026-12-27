package dnsdist

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/quicvarint"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// rawField is one field of a request that no HTTP library would send.
type rawField struct{ name, value string }

// rawH2 sends one HTTP/2 request with exactly these fields and waits until dnsdist
// answered it, refused it below HTTP, or closed the connection.
func (e *deviceEdge) rawH2(ctx context.Context, fields []rawField, body []byte) error {
	config := e.tls.Clone()
	config.NextProtos = []string{"h2"}
	conn, err := (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", e.doh)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	var out, block bytes.Buffer
	out.WriteString(http2.ClientPreface)
	encoder := hpack.NewEncoder(&block)
	for _, f := range fields {
		_ = encoder.WriteField(hpack.HeaderField{Name: f.name, Value: f.value})
	}
	fr := http2.NewFramer(&out, conn)
	_ = fr.WriteSettings()
	_ = fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: block.Bytes(), EndHeaders: true, EndStream: body == nil})
	if body != nil {
		_ = fr.WriteData(1, true, body)
	}
	if _, err := conn.Write(out.Bytes()); err != nil {
		return err
	}
	for {
		f, err := fr.ReadFrame()
		if err != nil {
			return nil // dnsdist ends the connection of a request it does not accept
		}
		if f.Header().StreamID == 1 && (f.Header().Flags.Has(http2.FlagDataEndStream) || f.Header().Type == http2.FrameRSTStream) {
			return nil
		}
	}
}

// rawH3 is rawH2 for HTTP/3. The fields are QPACK literals (RFC 9204 4.5.6).
func (e *deviceEdge) rawH3(ctx context.Context, fields []rawField, body []byte) error {
	config := e.tls.Clone()
	config.NextProtos = []string{"h3"}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, e.doh3, config, &quic.Config{})
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseWithError(0x100, "") }()
	control, err := conn.OpenUniStream()
	if err != nil {
		return err
	}
	if _, err := control.Write([]byte{0, 4, 0}); err != nil { // the control stream with empty SETTINGS
		return err
	}
	literal := func(b []byte, first, limit byte, s string) []byte { // a number with a prefix (RFC 9204 4.1.1), then s
		if len(s) < int(limit) {
			b = append(b, first|byte(len(s))) //nolint:gosec // G115: below limit
		} else {
			b = binary.AppendUvarint(append(b, first|limit), uint64(len(s))-uint64(limit))
		}
		return append(b, s...)
	}
	block := []byte{0, 0}
	for _, f := range fields {
		block = literal(literal(block, 0x20, 7, f.name), 0, 127, f.value)
	}
	frame := func(typ byte, p []byte) []byte {
		return append(quicvarint.Append([]byte{typ}, uint64(len(p))), p...)
	}
	out := frame(1, block)
	if body != nil {
		out = append(out, frame(0, body)...)
	}
	st, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	_ = st.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := st.Write(out); err != nil {
		return err
	}
	_ = st.Close()
	_, _ = io.Copy(io.Discard, st) // ends with the answer or with a refused stream
	return nil
}

// checkRawRequests sends paths that no HTTP library sends. A request without a path is
// still DNS over HTTPS: nobody becomes an anonymous client of an edge for devices only
// by leaving the path out, and no credential is overlooked because of it.
func (e *deviceEdge) checkRawRequests(t *testing.T, b *deviceBackend, header, unknown string) {
	t.Helper()
	const noPath = "none" // no :path field at all, instead of an empty one
	send := func(name, method, path, authorization string) []*dns.Msg {
		t.Helper()
		var sent []*dns.Msg
		for protocol, raw := range map[string]func(context.Context, []rawField, []byte) error{"doh": e.rawH2, "doh3": e.rawH3} {
			q := question(name+"."+protocol+".example.", dns.TypeA)
			wire, err := q.Pack()
			if err != nil {
				t.Fatal(err)
			}
			target, body := path, wire
			if method == http.MethodGet {
				target, body = strings.TrimSuffix(path, "?")+"?dns="+base64.RawURLEncoding.EncodeToString(wire), nil
			}
			// With this scheme the HTTP/2 library of dnsdist does not check the path.
			fields := []rawField{{":method", method}, {":scheme", "x"}, {":authority", "localhost"}}
			if path != noPath {
				fields = append(fields, rawField{":path", target})
			}
			fields = append(fields, rawField{"content-type", "application/dns-message"})
			if authorization != "" {
				fields = append(fields, rawField{"authorization", authorization})
			}
			if err := raw(t.Context(), fields, body); err != nil {
				t.Fatalf("%s %s %q: %v", protocol, method, path, err)
			}
			sent = append(sent, q)
		}
		return sent
	}
	// These requests are read: one with a path and a credential arrives.
	for _, q := range send("raw-control", http.MethodPost, "/dns-query", "Bearer "+header) {
		if clients := b.clients(q.Question[0].Name); len(clients) == 0 || !clients[0].Device.Verified() {
			t.Fatalf("%s with a valid credential: %+v", q.Question[0].Name, clients)
		}
	}
	for i, path := range []string{noPath, "", "?", "*", "/", "x", "/dns-query#", "https://localhost/dns-query"} {
		for name, authorization := range map[string]string{"nothing": "", "broken": "Bearer kdd_", "unknown": "Bearer " + unknown} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				for _, q := range send("raw-"+strconv.Itoa(i)+"-"+name+"-"+strings.ToLower(method), method, path, authorization) {
					if clients := b.clients(q.Question[0].Name); len(clients) != 0 {
						t.Errorf("%s for the path %q reached the backend, with a credential: %v", q.Question[0].Name, path, clients[0].Device != nil)
					}
				}
			}
		}
	}
}
