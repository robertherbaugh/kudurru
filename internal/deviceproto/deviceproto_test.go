package deviceproto_test

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	proto "github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The examples of dev-docs/device-agent.md section 5. They belong together: one
// instance, one encryption key (000102…1e1f), one set of secrets.
const (
	instance  = "6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914"
	deviceID  = "k7q2mfa5xw3c"
	agentWire = "kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8"
	tokenWire = "kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8" //nolint:gosec // G101: a published vector
	caPin     = "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="

	bundleJSON = `{"i":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","t":"kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8","p":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],"e":[{"n":"home","d":"https://192.168.1.10:8443/dns-query","u":"pin","s":"lan"},{"n":"away","d":"https://dns.home.example:8443/dns-query","u":"pin","s":"public"}],"x":1798189200}`
	bundleLink = `kudurru-agent://enroll#kdl1_eyJpIjoiNmYxZDJjM2EtOGI0ZS00ZjdhLTljMjEtNWRlMGE3YjNjOTE0IiwidCI6ImtkZV90NG02enFwMmhkN25fUUVGQ1EwUkZSa2RJU1VwTFRFMU9UMUJSVWxOVVZWWlhXRmxhVzF4ZFhsOCIsInAiOlsic2hhMjU2L1pYOWJXL2FDNFJrZld3ZjlDcFE2SmJoMTJTeUhHaFV4T0dKUkpMSXl2ZEk9Il0sImUiOlt7Im4iOiJob21lIiwiZCI6Imh0dHBzOi8vMTkyLjE2OC4xLjEwOjg0NDMvZG5zLXF1ZXJ5IiwidSI6InBpbiIsInMiOiJsYW4ifSx7Im4iOiJhd2F5IiwiZCI6Imh0dHBzOi8vZG5zLmhvbWUuZXhhbXBsZTo4NDQzL2Rucy1xdWVyeSIsInUiOiJwaW4iLCJzIjoicHVibGljIn1dLCJ4IjoxNzk4MTg5MjAwfQ`

	helloJSON  = `{"instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","node":"dns1","protocolMin":1,"protocol":1,"time":"2026-12-25T08:00:00Z"}`
	enrollJSON = `{"credential":{"id":"k7q2mfa5xw3c","sha256":"9936b74d5c2b6f749ffd53a45b20672238398f3262a83fca350b7189ac17f8ad"},"activation":"token","device":{"hostname":"Danas Laptop","platform":"windows","osVersion":"10.0.26200","arch":"amd64","agentVersion":"0.3.0","machine":"cf1031cb81147cca113357e2481c8abea021685d32e30e412deed696f7b4d485"}}`
	configJSON = `{"format":1,"protocol":1,"instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","tag":"5f0c91d2a7b34e68","device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop"},"endpoints":[{"id":"home","dns":"https://192.168.1.10:8443/dns-query","api":"https://192.168.1.10:8443/kudurru-agent/v1","addresses":[],"trust":"pin","scope":"lan","http3":false},{"id":"away","dns":"https://dns.home.example:8443/dns-query","api":"https://dns.home.example:8443/kudurru-agent/v1","addresses":[],"trust":"pin","scope":"public","http3":false}],"pins":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],"policy":{"failMode":"open","portalBypassSeconds":300,"maxPauseSeconds":3600,"strict":false,"protected":false,"removalCodeHash":"","internalDomains":[],"trustedNetworks":[],"updateChannel":"stable"},"logging":{"mode":"full","address":true,"notice":""},"refreshSeconds":900,"statusSeconds":300,"rotate":false}`
	enrolled   = `{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop","state":"active"},"activation":null,"config":` + configJSON + `}`
	browser    = `{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop","state":"pending"},"activation":{"url":"https://dns.home.example/devices/activate","code":"7QKM-2XPA","expiresAt":"2026-12-25T08:10:00Z"},"config":null}`
	statusJSON = `{"agentVersion":"0.3.0","osVersion":"10.0.26200","protection":"protected","reason":"","since":"2026-12-25T08:01:12Z","strict":"off","endpoint":"home","endpoints":[{"id":"home","ok":true,"reason":"","checkedAt":"2026-12-25T08:01:12Z"},{"id":"away","ok":false,"reason":"timeout","checkedAt":"2026-12-25T08:01:15Z"}],"gaps":[{"from":"2026-12-24T19:03:00Z","to":"2026-12-24T19:41:00Z","reason":"server_unreachable"}],"tamper":[{"at":"2026-12-24T18:55:10Z","kind":"dns_settings_changed"}]}`
	rotateJSON = `{"credential":{"id":"r5dy7gsu4mqe","sha256":"2cbb2592a34297b2ae78426363aea82a93eb772404b317f3ac846272874281eb"}}`
	errorJSON  = `{"error":{"key":"license_required","message":"this server cannot enroll another device; ask its administrator"}}`
)

func encryptionKey() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i)
	}
	return k
}

// messages are the bodies that are read strictly, with a constructor of the type.
var messages = map[string]struct {
	body  string
	empty func() any
}{
	"hello":          {helloJSON, func() any { return new(proto.Hello) }},
	"enroll":         {enrollJSON, func() any { return new(proto.EnrollRequest) }},
	"enroll reply":   {enrolled, func() any { return new(proto.EnrollReply) }},
	"browser reply":  {browser, func() any { return new(proto.EnrollReply) }},
	"config":         {configJSON, func() any { return new(proto.Config) }},
	"status":         {statusJSON, func() any { return new(proto.Status) }},
	"rotate request": {rotateJSON, func() any { return new(proto.RotateRequest) }},
}

func TestExamplesRoundTrip(t *testing.T) {
	for name, m := range messages {
		t.Run(name, func(t *testing.T) {
			v := m.empty()
			if err := proto.DecodeStrict([]byte(m.body), v); err != nil {
				t.Fatal(err)
			}
			got, err := proto.Encode(v)
			if err != nil || string(got) != m.body {
				t.Fatalf("encoded again (%v):\n%s\nwant\n%s", err, got, m.body)
			}
		})
	}
	got, err := proto.Encode(proto.ErrorBody{Error: proto.ErrorInfo{Key: proto.ErrKeyLicenseRequired, Message: proto.LicenseMessage}})
	if err != nil || string(got) != errorJSON {
		t.Fatalf("error body %s, %v", got, err)
	}
}

func TestStrictDecodingRefuses(t *testing.T) {
	for name, m := range messages {
		first := m.body[1:strings.IndexByte(m.body, ':')] // the first field's name in quotes
		for what, body := range map[string]string{
			"an unknown field":           `{"zzz":1,` + m.body[1:],
			"an unknown field at last":   m.body[:len(m.body)-1] + `,"zzz":null}`,
			"a repeated field":           m.body[:len(m.body)-1] + `,` + first + `:null}`,
			"another case":               strings.Replace(m.body, first, strings.ToUpper(first), 1),
			"data after the end":         m.body + `{}`,
			"a wrong type":               `[]`,
			"a string for the body":      `"x"`,
			"nothing":                    ``,
			"null":                       `null`,
			"an empty object":            `{}`,
			"a missing first field":      "{" + strings.TrimPrefix(m.body[1:], firstMember(m.body)),
			"null for the first field":   strings.Replace(m.body, firstMember(m.body), first+":null,", 1),
			"invalid UTF-8 in a string":  strings.Replace(m.body, `":"`, "\":\"\xff", 1),
			"white space and a sentence": m.body + ` x`,
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				if body == m.body {
					t.Fatal("the case changes nothing")
				}
				err := proto.DecodeStrict([]byte(body), m.empty())
				if !errors.Is(err, proto.ErrInvalid) {
					t.Fatalf("error %v, want ErrInvalid", err)
				}
			})
		}
		t.Run(name+"/white space is fine", func(t *testing.T) {
			if err := proto.DecodeStrict([]byte("\n "+strings.Replace(m.body, `":`, `" : `, 3)+"\r\n"), m.empty()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// firstMember cuts `"name":value,` from the front of an object, for the two shapes
// that the examples begin with.
func firstMember(body string) string {
	rest := body[1:]
	depth := 0
	for i, c := range rest {
		switch c {
		case '{', '[':
			depth++
		case '}', ']':
			if depth--; depth < 0 {
				return rest[:i]
			}
		case ',':
			if depth == 0 {
				return rest[:i+1]
			}
		}
	}
	return rest
}

func TestNestedUnknownFieldIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"config endpoint": strings.Replace(configJSON, `"http3":false}`, `"http3":false,"run":"x"}`, 1),
		"config policy":   strings.Replace(configJSON, `"updateChannel":"stable"`, `"updateChannel":"stable","updateURL":"https://x"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := proto.DecodeStrict([]byte(body), new(proto.Config)); !errors.Is(err, proto.ErrInvalid) {
				t.Fatalf("error %v", err)
			}
		})
	}
	facts := strings.Replace(enrollJSON, `"arch":"amd64"`, `"arch":"amd64","ssid":"home"`, 1)
	if err := proto.DecodeStrict([]byte(facts), new(proto.EnrollRequest)); !errors.Is(err, proto.ErrInvalid) {
		t.Fatalf("error %v", err)
	}
	gap := strings.Replace(statusJSON, `"reason":"server_unreachable"}`, `"reason":"server_unreachable","ip":"192.0.2.1"}`, 1)
	if err := proto.DecodeStrict([]byte(gap), new(proto.Status)); !errors.Is(err, proto.ErrInvalid) {
		t.Fatalf("error %v", err)
	}
}

func TestLenientReaders(t *testing.T) {
	h, err := proto.DecodeHello([]byte(strings.Replace(helloJSON, "{", `{"motd":"x",`, 1)))
	if err != nil || h.Instance != instance || h.Node != "dns1" || h.Time.String() != "2026-12-25T08:00:00Z" {
		t.Fatalf("%+v %v", h, err)
	}
	if _, err := proto.DecodeHello([]byte(`{"instance":"x"}`)); !errors.Is(err, proto.ErrInvalid) {
		t.Fatalf("a hello without an instance: %v", err)
	}
	e := proto.DecodeError([]byte(`{"error":{"key":"brand_new","message":"m","hint":"h","more":1},"took_ms":0.4}`))
	if e.Key != "brand_new" || e.Message != "m" || e.Hint != "h" || e.Key.Status() != 0 {
		t.Fatalf("%+v", e)
	}
	if e := proto.DecodeError([]byte(`<html>`)); e != (proto.ErrorInfo{}) {
		t.Fatalf("%+v", e)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := func(t *testing.T) *proto.Config {
		t.Helper()
		c := new(proto.Config)
		if err := proto.DecodeStrict([]byte(configJSON), c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for name, change := range map[string]func(*proto.Config){
		"format of the future":     func(c *proto.Config) { c.Format, c.Protocol = proto.FormatMax+1, proto.FormatMax+1 },
		"no endpoint":              func(c *proto.Config) { c.Endpoints = nil },
		"nine endpoints":           func(c *proto.Config) { c.Endpoints = make([]proto.Endpoint, 9) },
		"repeated endpoint":        func(c *proto.Config) { c.Endpoints[1].ID = "home" },
		"http":                     func(c *proto.Config) { c.Endpoints[0].DNS = "http://192.168.1.10/dns-query" },
		"user name":                func(c *proto.Config) { c.Endpoints[0].DNS = "https://a@dns.home.example/dns-query" },
		"query":                    func(c *proto.Config) { c.Endpoints[0].DNS += "?x=1" },
		"other API path":           func(c *proto.Config) { c.Endpoints[0].API = "https://dns.home.example/api/v1" },
		"zone in an address":       func(c *proto.Config) { c.Endpoints[0].Addresses = []string{"fe80::1%eth0"} },
		"auto on the wire":         func(c *proto.Config) { c.Endpoints[0].Trust = "auto" },
		"pin without pins":         func(c *proto.Config) { c.Pins = nil },
		"short pin":                func(c *proto.Config) { c.Pins = []string{"sha256/AAAA"} },
		"five pins":                func(c *proto.Config) { c.Pins = []string{caPin, caPin, caPin, caPin, caPin} },
		"portal bypass":            func(c *proto.Config) { c.Policy.PortalBypassSeconds = 1801 },
		"pause":                    func(c *proto.Config) { c.Policy.MaxPauseSeconds = 86401 },
		"protected without a hash": func(c *proto.Config) { c.Policy.Protected = true },
		"hash without protected":   func(c *proto.Config) { c.Policy.RemovalCodeHash = proto.RemovalCodeHash(encryptionKey(), deviceID) },
		"line break in a domain":   func(c *proto.Config) { c.Policy.InternalDomains = []string{"corp.example\nnameserver 192.0.2.1"} },
		"space in a domain":        func(c *proto.Config) { c.Policy.InternalDomains = []string{"corp example"} },
		"upper-case domain":        func(c *proto.Config) { c.Policy.InternalDomains = []string{"Corp.example"} },
		"trusted network without a pin": func(c *proto.Config) {
			c.Policy.TrustedNetworks = []proto.TrustedNetwork{{Name: "office", URL: "https://a.example"}}
		},
		"refresh":     func(c *proto.Config) { c.RefreshSeconds = 59 },
		"status":      func(c *proto.Config) { c.StatusSeconds = 86401 },
		"log mode":    func(c *proto.Config) { c.Logging.Mode = "some" },
		"long notice": func(c *proto.Config) { c.Logging.Notice = strings.Repeat("ü", 501) },
		"tag":         func(c *proto.Config) { c.Tag = "5F0C91D2A7B34E68" },
		"device":      func(c *proto.Config) { c.Device.Name = "Danas Laptop" },
	} {
		t.Run(name, func(t *testing.T) {
			c := valid(t)
			change(c)
			if err := c.Validate(); !errors.Is(err, proto.ErrInvalid) {
				t.Fatalf("error %v", err)
			}
		})
	}
	c := valid(t)
	c.Policy.Protected, c.Policy.RemovalCodeHash = true, proto.RemovalCodeHash(proto.RemovalKey(encryptionKey()), deviceID)
	c.Policy.InternalDomains = []string{"corp.example", "_msdcs.corp.example"}
	c.Policy.TrustedNetworks = []proto.TrustedNetwork{{Name: "office", URL: "https://inside.corp.example/", SPKI: caPin}}
	c.Endpoints[1].Trust, c.Endpoints[1].Addresses = proto.TrustWebPKI, []string{"192.0.2.10", "2001:db8::10"}
	c.Logging.Notice = "two\nlines"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStatusValidate(t *testing.T) {
	for name, change := range map[string]func(*proto.Status){
		"protection":     func(s *proto.Status) { s.Protection = "fine" },
		"reason":         func(s *proto.Status) { s.Reason = "example.com" },
		"strict":         func(s *proto.Status) { s.Strict = "" },
		"endpoint":       func(s *proto.Status) { s.Endpoint = "Home!" },
		"nine endpoints": func(s *proto.Status) { s.Endpoints = make([]proto.EndpointStatus, 9) },
		"ok with reason": func(s *proto.Status) { s.Endpoints[0].Reason = proto.EndpointTimeout },
		"gap backwards":  func(s *proto.Status) { s.Gaps[0].To = proto.NewTime(time.Unix(0, 0)) },
		"17 gaps":        func(s *proto.Status) { s.Gaps = make([]proto.Gap, 17) },
		"17 tampers":     func(s *proto.Status) { s.Tamper = make([]proto.Tamper, 17) },
		"tamper kind":    func(s *proto.Status) { s.Tamper[0].Kind = "other" },
		"version":        func(s *proto.Status) { s.AgentVersion = "0.3.0\n" },
	} {
		t.Run(name, func(t *testing.T) {
			s := new(proto.Status)
			if err := proto.DecodeStrict([]byte(statusJSON), s); err != nil {
				t.Fatal(err)
			}
			change(s)
			if err := s.Validate(); !errors.Is(err, proto.ErrInvalid) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestBundle(t *testing.T) {
	want := proto.Bundle{
		Instance: instance, Token: tokenWire, Pins: []string{caPin}, ExpiresAt: 1798189200,
		Endpoints: []proto.BundleEndpoint{
			{ID: "home", DNS: "https://192.168.1.10:8443/dns-query", Trust: proto.TrustPin, Scope: proto.ScopeLAN},
			{ID: "away", DNS: "https://dns.home.example:8443/dns-query", Trust: proto.TrustPin, Scope: proto.ScopePublic},
		},
	}
	if raw, err := proto.Encode(want); err != nil || string(raw) != bundleJSON {
		t.Fatalf("JSON %s, %v", raw, err)
	}
	encoded, err := want.Encode()
	if err != nil || proto.Link(encoded) != bundleLink {
		t.Fatalf("link %s, %v", proto.Link(encoded), err)
	}
	for name, text := range map[string]string{
		"link": bundleLink, "bare bundle": encoded, "white space": "\r\n  " + bundleLink + " \t\n",
		"byte order mark": "\ufeff" + bundleLink + "\r\n",
	} {
		got, err := proto.ParseBundle(text)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	config := new(proto.Config)
	if err := proto.DecodeStrict([]byte(configJSON), config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want.Resolve(), config.Endpoints) {
		t.Fatalf("resolved endpoints %+v", want.Resolve())
	}
	made := proto.NewBundle(instance, []string{caPin}, config.Endpoints)
	made.Token, made.ExpiresAt = tokenWire, 1798189200
	if again, err := made.Encode(); err != nil || again != encoded {
		t.Fatalf("NewBundle gives %s, %v", again, err)
	}
	// A static node's bundle holds the credential, a browser enrollment none.
	made.Token, made.Credential, made.ExpiresAt = "", agentWire, 0
	if _, err := made.Encode(); err != nil {
		t.Fatal(err)
	}
	made.Credential = ""
	if _, err := made.Encode(); err != nil {
		t.Fatal(err)
	}
	made.Endpoints[0].API = "https://api.home.example/kudurru-agent/v1"
	if got := made.Resolve()[0].API; got != "https://api.home.example/kudurru-agent/v1" {
		t.Fatalf("API %s", got)
	}
}

func TestBundleRefusals(t *testing.T) {
	encode := func(s string) string { return "kdl1_" + b64(s) }
	for name, text := range map[string]string{
		"empty":                "",
		"another link":         "https://dns.home.example/",
		"another scheme":       "kudurru://enroll#" + strings.TrimPrefix(bundleLink, proto.LinkPrefix),
		"cut":                  bundleLink[:len(bundleLink)-9],
		"line break inside":    bundleLink[:100] + "\n" + bundleLink[100:],
		"padding":              bundleLink + "==",
		"too long":             "kdl1_" + strings.Repeat("A", proto.MaxBundleBytes),
		"unknown field":        encode(strings.Replace(bundleJSON, "{", `{"z":1,`, 1)),
		"unknown nested field": encode(strings.Replace(bundleJSON, `{"n"`, `{"run":"x","n"`, 1)),
		"data after the end":   encode(bundleJSON + "{}"),
		"token and credential": encode(strings.Replace(bundleJSON, `"t":`, `"c":"`+agentWire+`","t":`, 1)),
		"token as credential":  encode(strings.Replace(bundleJSON, `"t":`, `"c":`, 1)),
		"no endpoint":          encode(`{"i":"` + instance + `","e":[]}`),
		"http":                 encode(strings.Replace(bundleJSON, "https://192", "http://192", 1)),
		"auto":                 encode(strings.Replace(bundleJSON, `"u":"pin"`, `"u":"auto"`, 1)),
		"pin without pins":     encode(strings.Replace(bundleJSON, `"p":["`+caPin+`"],`, "", 1)),
		"short instance":       encode(strings.Replace(bundleJSON, instance, "x", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := proto.ParseBundle(text)
			if !errors.Is(err, proto.ErrBundle) {
				t.Fatalf("error %v, want ErrBundle", err)
			}
			if strings.Contains(err.Error(), "QEFCQ0RF") {
				t.Fatal("the error holds a secret")
			}
		})
	}
	for _, text := range []string{"kdl2_abc", proto.LinkPrefix + "kdl17_eyJ"} {
		if _, err := proto.ParseBundle(text); !errors.Is(err, proto.ErrBundleNewer) {
			t.Errorf("%s: %v, want ErrBundleNewer", text, err)
		}
	}
}

func TestNegotiate(t *testing.T) {
	for _, tc := range []struct {
		aMin, aMax, pMin, pMax, want int
		outcome                      proto.Negotiated
	}{
		{1, 1, 1, 1, 1, proto.FormatAgreed},
		{1, 2, 1, 1, 1, proto.FormatAgreed},
		{2, 3, 1, 2, 2, proto.FormatAgreed},
		{1, 1, 2, 3, 0, proto.AgentTooOld},
		{3, 4, 1, 2, 0, proto.ServerTooOld},
	} {
		if n, outcome := proto.Negotiate(tc.aMin, tc.aMax, tc.pMin, tc.pMax); n != tc.want || outcome != tc.outcome {
			t.Errorf("%+v: %d %d", tc, n, outcome)
		}
	}
}

func TestCheckHeader(t *testing.T) {
	const vector = "1798185600.oKGio6SlpqeoqaqrrK2urw.oaWs9DTkKnlKbBjjFiMH1XSopJgZXuA2WFh9Uo73zEM"
	key, at := proto.CheckKey(encryptionKey()), time.Unix(1798185600, 0)
	for _, d := range []time.Duration{0, time.Minute, -time.Minute} {
		if !proto.VerifyCheck(key, vector, at.Add(d)) {
			t.Errorf("the vector does not verify at %s", d)
		}
	}
	made := proto.SignCheck(key, at)
	if !proto.VerifyCheck(key, made, at) || made == proto.SignCheck(key, at) {
		t.Fatal("a new header does not verify or repeats")
	}
	for name, tc := range map[string]struct {
		value string
		at    time.Time
	}{
		"too late":      {vector, at.Add(61 * time.Second)},
		"too early":     {vector, at.Add(-61 * time.Second)},
		"other time":    {"1798185601" + vector[10:], at},
		"empty":         {"", at},
		"no mac":        {vector[:33], at},
		"no nonce":      {"1798185600.", at},
		"long":          {vector + strings.Repeat("A", 200), at},
		"dots only":     {"..", at},
		"changed nonce": {strings.Replace(vector, "oKG", "oKH", 1), at},
	} {
		if proto.VerifyCheck(key, tc.value, tc.at) {
			t.Errorf("%s verifies", name)
		}
	}
	if proto.VerifyCheck(proto.CheckKey(make([]byte, 32)), vector, at) {
		t.Error("another key verifies")
	}
}

func TestRemovalCode(t *testing.T) {
	key := proto.RemovalKey(encryptionKey())
	const wantHash = "v1$cf7fab26d1bd657fc771c7ee3b52bc94$4ae9c43afeb0ac2f471a1d2ba02dec6209bfb8f1760f04dde5752867f88f9fec"
	code, hash := proto.RemovalCode(key, deviceID), proto.RemovalCodeHash(key, deviceID)
	if code != "YQTPC-WDH5Z" || hash != wantHash || !proto.ValidRemovalCodeHash(hash) {
		t.Fatalf("code %s, hash %s", code, hash)
	}
	for _, in := range []string{code, "yqtpcwdh5z", " YQTPC WDH5Z ", "yq-tp-c wdh-5z"} {
		if !proto.CheckRemovalCode(hash, in) {
			t.Errorf("%q is refused", in)
		}
	}
	for _, in := range []string{"", "YQTPC", "YQTPC-WDH5A", "YQTPC-WDH5Z1"} {
		if proto.CheckRemovalCode(hash, in) {
			t.Errorf("%q is accepted", in)
		}
	}
	for _, bad := range []string{"", "v2" + hash[2:], hash[:len(hash)-1], strings.ToUpper(hash)} {
		if proto.CheckRemovalCode(bad, code) || proto.ValidRemovalCodeHash(bad) {
			t.Errorf("hash %q is accepted", bad)
		}
	}
}

func TestMachineHash(t *testing.T) {
	if got := proto.MachineHash(instance, "4c4c4544-0042-3510-8052-b4c04f564433"); got != "cf1031cb81147cca113357e2481c8abea021685d32e30e412deed696f7b4d485" {
		t.Fatal(got)
	}
}

func TestActivationCode(t *testing.T) {
	code, ok := proto.ParseActivationCode(" 7qkm-2xpa ")
	if !ok || code != "7QKM2XPA" || proto.FormatActivationCode(code) != "7QKM-2XPA" {
		t.Fatalf("%q %v", code, ok)
	}
	for _, s := range []string{"", "7QKM-2XP", "7QKM-2XPAB", "7QKM-2XP1"} {
		if _, ok := proto.ParseActivationCode(s); ok {
			t.Errorf("%q is accepted", s)
		}
	}
	made := proto.NewActivationCode()
	if back, ok := proto.ParseActivationCode(proto.FormatActivationCode(made)); !ok || back != made || len(proto.ActivationDigest(made)) != 64 {
		t.Fatalf("code %q", made)
	}
}

// TestDNSVectors reads the query of 5.6 and the refusal of 5.8 with the DNS library
// of the server.
func TestDNSVectors(t *testing.T) {
	query, refusal := new(dns.Msg), new(dns.Msg)
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wire := unhex("000001000001000000000001076578616d706c6503636f6d000001000100002904d0000000000000")
	if len(wire) != 40 {
		t.Fatalf("the query has %d bytes", len(wire))
	}
	if err := query.Unpack(wire); err != nil || query.Id != 0 || query.Question[0].Name != "example.com." || query.IsEdns0() == nil {
		t.Fatalf("query %v %v", query, err)
	}
	if err := refusal.Unpack(unhex("000081050001000000000001076578616d706c6503636f6d000001000100002904d000000000001c000f001800126b7564757272753a6465766963652d756e6b6e6f776e")); err != nil {
		t.Fatal(err)
	}
	ede, ok := refusal.IsEdns0().Option[0].(*dns.EDNS0_EDE)
	if !ok {
		t.Fatal("no Extended DNS Error")
	}
	if r, ok := proto.ParseRefusal(refusal.Rcode, ede.InfoCode, ede.ExtraText); !ok || r != proto.RefusalUnknown {
		t.Fatalf("refusal %q %v", r, ok)
	}
	if proto.RcodeRefused != dns.RcodeRefused || proto.RcodeServerFailure != dns.RcodeServerFailure ||
		proto.EDENotReady != dns.ExtendedErrorCodeNotReady || proto.EDEProhibited != dns.ExtendedErrorCodeProhibited {
		t.Fatal("a DNS number differs from the library")
	}
}

func TestRefusals(t *testing.T) {
	for _, r := range proto.Refusals() {
		rcode, info := r.Answer()
		if got, ok := proto.ParseRefusal(rcode, info, string(r)); !ok || got != r {
			t.Errorf("%s does not read back", r)
		}
		if _, ok := proto.ParseRefusal(0, info, string(r)); ok {
			t.Errorf("%s is accepted with NOERROR", r)
		}
	}
	if rcode, info := proto.RefusalUnavailable.Answer(); rcode != 2 || info != 14 {
		t.Errorf("unavailable: %d %d", rcode, info)
	}
	if _, ok := proto.ParseRefusal(5, 18, "kudurru:device-other"); ok {
		t.Error("an unknown text is accepted")
	}
}

func TestParseHealth(t *testing.T) {
	for text, want := range map[string]proto.Health{
		"dns1 42 device": {Node: "dns1", Epoch: "42", Device: true},
		"dns1 42":        {Node: "dns1", Epoch: "42"},
	} {
		if got, ok := proto.ParseHealth(text); !ok || got != want {
			t.Errorf("%q: %+v %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "ok", "dns1 42 devices", "dns1  42", "dns1 42 device x", " 42"} {
		if h, ok := proto.ParseHealth(text); ok || h.Device {
			t.Errorf("%q is accepted: %+v", text, h)
		}
	}
}

func TestErrorKeys(t *testing.T) {
	for key, want := range map[proto.ErrorKey]int{
		proto.ErrKeyInvalid: 400, proto.ErrKeyFormatUnsupported: 400,
		proto.ErrKeyTokenInvalid: 401, proto.ErrKeyTokenExpired: 401, proto.ErrKeyTokenUsed: 401, proto.ErrKeyDeviceUnknown: 401,
		proto.ErrKeyLicenseRequired: 402,
		proto.ErrKeyDevicePending:   403, proto.ErrKeyDeviceUnconfirmed: 403, proto.ErrKeyDeviceDisabled: 403, proto.ErrKeyDeviceExpired: 403, proto.ErrKeyDeviceProtected: 403,
		proto.ErrKeyCredentialConflict: 409, proto.ErrKeyRotationNotDue: 409,
		proto.ErrKeyTooLarge: 413, proto.ErrKeyRateLimited: 429,
		proto.ErrKeyReadOnly: 503, proto.ErrKeyUnavailable: 503, proto.ErrKeyGenerationPending: 503, proto.ErrKeyCompletionUnknown: 503,
		proto.ErrKeyInternal: 500,
	} {
		if key.Status() != want {
			t.Errorf("%s: %d, want %d", key, key.Status(), want)
		}
	}
	for _, tc := range []struct {
		status int
		key    proto.ErrorKey
		final  bool
	}{{400, "x", true}, {402, proto.ErrKeyLicenseRequired, true}, {503, proto.ErrKeyReadOnly, true}, {503, proto.ErrKeyUnavailable, false}, {429, proto.ErrKeyRateLimited, false}, {500, "", false}, {502, "", false}} {
		if proto.Final(tc.status, tc.key) != tc.final {
			t.Errorf("Final(%d, %s)", tc.status, tc.key)
		}
	}
}

func TestSeed(t *testing.T) {
	c := new(proto.Config)
	if err := proto.DecodeStrict([]byte(configJSON), c); err != nil {
		t.Fatal(err)
	}
	in := func() proto.SeedInput {
		return proto.SeedInput{Instance: c.Instance, Endpoints: append([]proto.Endpoint(nil), c.Endpoints...), Pins: append([]string(nil), c.Pins...), Logging: c.Logging}
	}
	base := proto.Seed(in())
	// The tag of a config must be the same on every node and after an update, so
	// the encoding under it is fixed here.
	if got := hex.EncodeToString(base[:]); got != seedVector {
		t.Fatalf("seed %s", got)
	}
	for name, change := range map[string]func(*proto.SeedInput){
		"instance": func(s *proto.SeedInput) { s.Instance += "x" },
		"endpoint": func(s *proto.SeedInput) { s.Endpoints[0].Scope = proto.ScopePublic },
		"order":    func(s *proto.SeedInput) { s.Endpoints[0], s.Endpoints[1] = s.Endpoints[1], s.Endpoints[0] },
		"pins":     func(s *proto.SeedInput) { s.Pins = nil },
		"logging":  func(s *proto.SeedInput) { s.Logging.Mode = proto.LogOff },
		"address":  func(s *proto.SeedInput) { s.Logging.Address = false },
	} {
		s := in()
		change(&s)
		if proto.Seed(s) == base {
			t.Errorf("%s does not change the seed", name)
		}
	}
	same := in()
	same.Logging.Notice = "a notice belongs to the group"
	same.Endpoints[0].Addresses = nil
	if proto.Seed(same) != base {
		t.Error("the notice or a nil list changes the seed")
	}
}

const seedVector = "182cef56e682b340d939d21827ca25640cda7c2d33c4726685979b3379cc88af"

func TestURLs(t *testing.T) {
	for s, ok := range map[string]bool{
		"https://dns.home.example/dns-query": true, "https://192.0.2.1:8443/dns-query": true, "https://[2001:db8::1]:8443/x": true,
		"https://DNS.Home.Example/": true, "https://dns.home.example": true,
		"http://dns.home.example/": false, "https://": false, "https:///x": false, "https://a:b@h.example/": false, "https://h.example:0/": false,
		"https://h.example:/": false, "https://h.example/?": false, "https://h.example/#": false, "https://h.example/?a=b": false,
		"https://0.0.0.0/": false, "https://[fe80::1%25eth0]/": false, "https://-h.example/": false, "https://h..example/": false,
		"https://\u212a.example/": false, "https://%E2%84%AA.example/": false, "https://b\u00fccher.example/": false, "https://xn--bcher-kva.example/": true,
		"//h.example/": false, "h.example": false, "": false, "https://h.example:99999/": false,
	} {
		if err := proto.CheckURL(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
	if got := proto.DefaultAPI("https://dns.home.example:8443/dns-query"); got != "https://dns.home.example:8443/kudurru-agent/v1" {
		t.Error(got)
	}
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"https://h.example/dns-query", "https://H.example:443/kudurru-agent/v1", true},
		{"https://h.example/dns-query", "https://h.example:8443/kudurru-agent/v1", false},
		{"https://h.example/", "https://api.h.example/", false},
	} {
		if proto.SameOrigin(tc.a, tc.b) != tc.same {
			t.Errorf("SameOrigin(%s, %s)", tc.a, tc.b)
		}
	}
}

func TestTime(t *testing.T) {
	local := time.Date(2026, 12, 25, 9, 0, 0, 999, time.FixedZone("x", 3600))
	if got := proto.NewTime(local).String(); got != "2026-12-25T08:00:00Z" {
		t.Fatal(got)
	}
	for _, s := range []string{"2026-12-25T08:00:00+00:00", "2026-12-25T08:00:00.5Z", "2026-12-25 08:00:00Z", "1798185600", ""} {
		if new(proto.Time).UnmarshalText([]byte(s)) == nil {
			t.Errorf("%q is accepted", s)
		}
	}
}

// The closed lists of 5.11, written out once more: a change here is a new format.
func TestClosedLists(t *testing.T) {
	if got := join(proto.Protections()); got != "protected unprotected blocked portal paused trusted_network" {
		t.Error(got)
	}
	if got := join(proto.Reasons()); got != " server_unreachable lan_only server_draining server_unavailable device_unknown device_disabled device_expired pin_mismatch bad_certificate clock_wrong wrong_server no_network no_network_dns captive_portal paused_by_user trusted_network dns_bypassed port53_busy loopback_blocked config_unsupported credential_ignored not_running" {
		t.Error(got)
	}
	if got := join(proto.EndpointReasons()); got != " resolve_failed timeout refused pin_mismatch bad_certificate wrong_server denied unavailable credential_ignored http_error" {
		t.Error(got)
	}
	if got := join(proto.StrictStates()) + "|" + join(proto.TamperKinds()); got != "off active failed|dns_settings_changed service_stopped agent_killed clock_set_back state_restored uninstall_refused" {
		t.Error(got)
	}
	if got := join(proto.FailModes()) + "|" + join(proto.UpdateChannels()) + "|" + join(proto.Trusts()) + "|" + join(proto.Scopes()); got != "open closed|stable beta manual|pin webpki|lan public" {
		t.Error(got)
	}
	if got := join(proto.LogModes()); got != "off full anonymize_client hide_domains hide_domains_clients nothing" {
		t.Error(got)
	}
	if got := join(proto.Platforms()); got != "macos windows linux" || proto.PlatformOf("darwin") != proto.PlatformMacOS || proto.PlatformOf("plan9") != "" {
		t.Error(got)
	}
}

func join[T ~string](list []T) string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = string(v)
	}
	return strings.Join(out, " ")
}

// TestCredentialRulesAgree compares the rules that this package repeats with those
// of devicecred, so that neither accepts what the other refuses.
func TestCredentialRulesAgree(t *testing.T) {
	for range 100 {
		wire, id := devicecred.Generate(devicecred.FormHeader)
		token, _ := devicecred.NewToken()
		b := proto.NewBundle(instance, []string{caPin}, []proto.Endpoint{{ID: "home", DNS: "https://192.0.2.1/dns-query", API: "https://192.0.2.1/kudurru-agent/v1", Trust: proto.TrustPin, Scope: proto.ScopeLAN}})
		b.Credential = wire
		if err := b.Validate(); err != nil {
			t.Fatal(err)
		}
		b.Credential, b.Token = "", token
		if err := b.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := (proto.NewCredential{ID: id, SHA256: devicecred.Hash(wire)}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, wire := range []string{agentWire[:59], agentWire + "A", tokenWire, "kdd_K" + agentWire[5:], agentWire[:59] + "+", agentWire[:16] + "-" + agentWire[17:]} {
		_, ok := devicecred.FromHeaderValue(wire)
		b := proto.Bundle{Instance: instance, Credential: wire, Endpoints: []proto.BundleEndpoint{{ID: "home", DNS: "https://192.0.2.1/dns-query", Trust: proto.TrustWebPKI, Scope: proto.ScopeLAN}}}
		if (b.Validate() == nil) != ok {
			t.Errorf("the packages disagree about a value of %d characters", len(wire))
		}
	}
}
