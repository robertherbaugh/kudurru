package dnsserver

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
)

// FuzzDeviceRequest holds the invariants of dev-docs/device-agent.md 3.1 and 5.6 for
// any path, any Authorization headers and any DNS message: nothing that starts like a
// credential becomes an anonymous query or a client ID, a listener for devices only
// answers nobody else, one that is off looks at no credential, only the two enrolled
// credentials are ever verified, and nothing panics.
func FuzzDeviceRequest(f *testing.F) {
	laptop, header := devicetest.New(f, "laptop", "default/roaming", devicecred.FormHeader)
	phone, path := devicetest.New(f, "phone", "default/roaming", devicecred.FormPath)
	question, _ := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET).Pack()
	health, _ := deviceQuestion(deviceproto.HealthName, dns.TypeTXT, dns.ClassINET).Pack()
	for _, seed := range []struct{ path, first, second string }{
		{"/dns-query", "", ""}, {"/dns-query", "Bearer " + header, ""}, {"/dns-query", "bearer\t" + header + " ", "Basic a2RkXzpr"},
		{"/dns-query/" + path, "", ""}, {"/dns-query/" + strings.ToUpper(path), "Basic a2RkXzpr", ""}, {"/dns-query/" + path + "/", "Bearer kde_", ""},
		{"/dns-query/%6bdd-" + path[4:], "Bearer kdd_\x00", ""}, {"//dns-query/" + path, "", ""}, {"/dns-query/kdd-\u212a", "", ""}, {"/dns-query/tv?x=/" + path, "", ""}, {"*", "", ""},
	} {
		f.Add(seed.path, seed.first, seed.second, question)
		f.Add(seed.path, seed.first, seed.second, health)
	}
	f.Add("/dns-query", "Bearer "+header, "", []byte{0, 0, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add("/dns-query", "Bearer "+header, "", []byte{0, 0, 0x28, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 1, 0, 1})

	p := newDevicePath(laptop, phone)
	p.gate = devicegate.New(devicegate.Options{})
	id := identify.New(p, nil)
	var client pipeline.Client
	seen := false
	chain := pipeline.MustNew(&ingress.Stage{NodeID: "node-a", Device: id.DeviceVerified}, id,
		control.New(control.Options{Identity: &control.Identity{NodeID: "node-a", Version: "1.2.3"}, Devices: p.gate, DeviceExempt: id.RateLimitExempt}), localAnswer{})
	chain.Observe(observerFunc(func(r *pipeline.Request) { client, seen = r.Client, true }))
	handler := &Handler{Chain: chain, Logger: quietLogger}
	f.Fuzz(func(t *testing.T, target, first, second string, wire []byte) {
		u, err := url.ParseRequestURI(target)
		if err != nil {
			return
		}
		for _, mode := range []DeviceMode{DevicesOff, DevicesAllow, DevicesOnly} {
			h := &dohHandler{h: handler, env: &env{}, path: DefaultDoHPath, proto: pipeline.ProtoDoH, maxBody: maxDNSMessage, clientIDs: true, devices: mode}
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(wire))
			r.URL = u
			r.Header.Set("Content-Type", dohMIME)
			var values []string
			for _, v := range []string{first, second} {
				if v != "" {
					values = append(values, v)
				}
			}
			r.Header["Authorization"] = values
			w := httptest.NewRecorder()
			client, seen = pipeline.Client{}, false
			func() {
				defer func() {
					if v := recover(); v != nil && v != http.ErrAbortHandler { //nolint:errorlint // a panic value
						panic(v)
					}
				}()
				h.ServeHTTP(w, r)
			}()
			device := client.Device
			if _, shaped, _ := devicecred.FromLabel(client.ClientID); shaped {
				t.Fatalf("%v: a credential became a client ID", mode)
			}
			if w.Header().Get(deviceproto.HeaderConfig) != "" && !device.Verified() {
				t.Fatalf("%v: a config tag for nobody", mode)
			}
			if !seen {
				continue
			}
			if mode == DevicesOff {
				if device != nil {
					t.Fatal("a listener without devices looked at a credential")
				}
				continue
			}
			if device == nil && mode == DevicesOnly {
				t.Fatal("a listener for devices only served an anonymous client")
			}
			if _, present, _ := devicecred.FromAuthorization(values); present && device == nil {
				t.Fatalf("%v: a credential in a header became an anonymous query", mode)
			}
			if rest, below := strings.CutPrefix(strings.ToLower(u.Path), DefaultDoHPath+"/kdd-"); below && device == nil {
				if _, shaped, _ := devicecred.FromLabel("kdd-" + rest); shaped {
					t.Fatalf("%v: a credential in the path became an anonymous query", mode)
				}
			}
			if device.Verified() && device.Cred != devicetest.Presented(t, header) && device.Cred != devicetest.Presented(t, path) {
				t.Fatalf("%v: %+v was verified", mode, device.Cred)
			}
		}
	})
}

type observerFunc func(*pipeline.Request)

func (f observerFunc) Observe(r *pipeline.Request, _ *pipeline.Response, _ error, _ time.Duration) {
	f(r)
}
