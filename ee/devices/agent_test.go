package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// equalJSON compares two documents without their white space and the order of fields.
func equalJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Errorf("got  %s\nwant %s", x, y)
	}
}

const (
	specEnroll = `{"credential":{"id":"k7q2mfa5xw3c",
   "sha256":"9936b74d5c2b6f749ffd53a45b20672238398f3262a83fca350b7189ac17f8ad"},
 "activation":"token",
 "device":{"hostname":"Danas Laptop","platform":"windows","osVersion":"10.0.26200",
   "arch":"amd64","agentVersion":"0.3.0",
   "machine":"cf1031cb81147cca113357e2481c8abea021685d32e30e412deed696f7b4d485"}}`
	specConfig = `{"format":1,"protocol":1,
 "instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","tag":"TAG",
 "device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop"},
 "endpoints":[
   {"id":"home","dns":"https://192.168.1.10:8443/dns-query",
    "api":"https://192.168.1.10:8443/kudurru-agent/v1","addresses":[],
    "trust":"pin","scope":"lan","http3":false},
   {"id":"away","dns":"https://dns.home.example:8443/dns-query",
    "api":"https://dns.home.example:8443/kudurru-agent/v1","addresses":[],
    "trust":"pin","scope":"public","http3":false}],
 "pins":["sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="],
 "policy":{"failMode":"open","portalBypassSeconds":300,"maxPauseSeconds":3600,
   "strict":false,"protected":false,"removalCodeHash":"","internalDomains":[],
   "trustedNetworks":[],"updateChannel":"stable"},
 "logging":{"mode":"full","address":true,"notice":""},
 "refreshSeconds":900,"statusSeconds":300,"rotate":ROTATE}`
	specStatus = `{"agentVersion":"0.3.0","osVersion":"10.0.26200","protection":"protected","reason":"",
 "since":"2026-12-25T08:01:12Z","strict":"off","endpoint":"home",
 "endpoints":[
   {"id":"home","ok":true,"reason":"","checkedAt":"2026-12-25T08:01:12Z"},
   {"id":"away","ok":false,"reason":"timeout","checkedAt":"2026-12-25T08:01:15Z"}],
 "gaps":[{"from":"2026-12-24T19:03:00Z","to":"2026-12-24T19:41:00Z",
   "reason":"server_unreachable"}],
 "tamper":[{"at":"2026-12-24T18:55:10Z","kind":"dns_settings_changed"}]}`
	specRotate = `{"credential":{"id":"r5dy7gsu4mqe",
  "sha256":"2cbb2592a34297b2ae78426363aea82a93eb772404b317f3ac846272874281eb"}}`
)

func configBody(tag, rotate string) string {
	return strings.NewReplacer("TAG", tag, "ROTATE", rotate).Replace(specConfig)
}

// TestExamples drives the handler with every example of dev-docs/device-agent.md 5.9 in
// the order in which a laptop sends them.
func TestExamples(t *testing.T) {
	w := newWorld(t)
	w.addTokenWire(specToken, devicev1.DeviceTokenSpec{Description: "Dana", Owner: "dana", MaxUses: 1, ExpiresAt: after(time.Hour), ReplaceSameMachine: true})
	hello := `{"instance":"6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914","node":"dns1","protocolMin":1,"protocol":1,"time":"2026-12-25T08:00:00Z"}`

	// 5.9.1, with the token and with the check header.
	a := w.call(request{method: "GET", path: "/hello", auth: specToken}).want(200, "")
	equalJSON(t, a.body, hello)
	a = w.call(request{method: "GET", path: "/hello", header: map[string]string{
		"Kudurru-Check": "1798185600.oKGio6SlpqeoqaqrrK2urw.oaWs9DTkKnlKbBjjFiMH1XSopJgZXuA2WFh9Uo73zEM",
	}}).want(200, "")
	equalJSON(t, a.body, hello)

	// 5.9.2
	a = w.call(request{method: "POST", path: "/enroll", auth: specToken, body: specEnroll}).want(201, "")
	if a.header.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type %q", a.header.Get("Content-Type"))
	}
	var reply deviceproto.EnrollReply
	a.into(&reply)
	tag := reply.Config.Tag
	enrolled := `{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop","state":"active"},"activation":null,"config":` + configBody(tag, "false") + `}`
	equalJSON(t, a.body, enrolled)
	a = w.call(request{method: "POST", path: "/enroll", auth: specToken, body: specEnroll}).want(200, "")
	equalJSON(t, a.body, enrolled)

	// 5.9.3
	a = w.call(request{method: "GET", path: "/config", auth: specFirst, header: map[string]string{"If-None-Match": `"0b7de1f25a9c4433"`}}).want(200, "")
	equalJSON(t, a.body, configBody(tag, "false"))
	if a.header.Get("ETag") != `"`+tag+`"` {
		t.Errorf("ETag %q", a.header.Get("ETag"))
	}
	for _, match := range []string{`"` + tag + `"`, `W/"` + tag + `"`, `"0000000000000000", "` + tag + `"`} {
		a = w.call(request{method: "GET", path: "/config", auth: specFirst, header: map[string]string{"If-None-Match": match}})
		if a.status != 304 || len(a.body) != 0 {
			t.Errorf("%s: %d %s", match, a.status, a.body)
		}
	}

	// 5.9.4
	w.wait(90 * time.Second)
	a = w.call(request{method: "POST", path: "/status", auth: specFirst, body: specStatus})
	if a.status != 204 || len(a.body) != 0 {
		t.Errorf("status: %d %s", a.status, a.body)
	}

	// 5.9.5: the credential is due, and 304 does not hide it.
	w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(24 * time.Hour) })
	w.wait(24 * time.Hour)
	a = w.call(request{method: "GET", path: "/config", auth: specFirst, header: map[string]string{"If-None-Match": `"` + tag + `"`}}).want(200, "")
	equalJSON(t, a.body, configBody(tag, "true"))
	a = w.call(request{method: "POST", path: "/rotate", auth: specFirst, body: specRotate}).want(200, "")
	var cfg deviceproto.Config
	a.into(&cfg)
	if cfg.Tag == tag {
		t.Error("the tag does not cover the credentials")
	}
	equalJSON(t, a.body, configBody(cfg.Tag, "false"))
	again := w.call(request{method: "POST", path: "/rotate", auth: specFirst, body: specRotate}).want(200, "")
	if string(again.body) != string(a.body) {
		t.Errorf("the same request again: %s", again.body)
	}
	w.call(request{method: "GET", path: "/config", auth: specSecond}).want(200, "")

	// 5.9.6
	a = w.call(request{method: "DELETE", path: "/device", auth: specSecond, header: map[string]string{"Kudurru-Agent-Format": ""}})
	if a.status != 204 || len(a.body) != 0 {
		t.Errorf("leave: %d %s", a.status, a.body)
	}
	w.call(request{method: "GET", path: "/config", auth: specSecond}).want(401, "device_unknown")

	want := []string{"device.enroll", "device.rotate", "device.leave"}
	if got := w.actions(); !slices.Equal(got, want) {
		t.Errorf("audit actions %v, want %v", got, want)
	}
	for i, actor := range []string{"device-token:t4m6zqp2hd7n", "device:k7q2mfa5xw3c", "device:k7q2mfa5xw3c"} {
		e := w.audits[i]
		if e.Actor.String() != actor || e.Resource.Name != "k7q2mfa5xw3c" || e.Resource.Kind != "Device" || e.Result != "success" {
			t.Errorf("audit event %+v", e)
		}
	}
	if w.audits[0].Request.IP != laptop.String() {
		t.Errorf("the event does not say where the enrollment came from: %+v", w.audits[0].Request)
	}
	if w.audits[0].Before != nil || w.audits[0].After == nil || w.audits[2].Before == nil || w.audits[2].After != nil {
		t.Error("Before and After")
	}
}

// TestBrowserExample is the second example of 5.9.2.
func TestBrowserExample(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	body := strings.Replace(specEnroll, `"activation":"token"`, `"activation":"browser"`, 1)
	w.call(request{method: "GET", path: "/hello"}).want(200, "")
	a := w.call(request{method: "POST", path: "/enroll", body: body}).want(201, "")
	var r deviceproto.EnrollReply
	a.into(&r)
	if r.Activation == nil {
		t.Fatalf("no activation: %s", a.body)
	}
	equalJSON(t, a.body, `{"device":{"id":"k7q2mfa5xw3c","name":"danas-laptop","displayName":"Danas Laptop","state":"pending"},
 "activation":{"url":"https://dns.home.example/devices/activate","code":"`+r.Activation.Code+`","expiresAt":"2026-12-25T08:10:00Z"},"config":null}`)
	if strings.Contains(r.Activation.URL, r.Activation.Code) {
		t.Error("the URL holds the code")
	}
}

// TestNothingUsable: a scan does not learn what this is.
func TestNothingUsable(t *testing.T) {
	w := newWorld(t)
	m := w.enrolled("a", devicev1.DeviceTokenSpec{})
	profile, _ := devicecred.Generate(devicecred.FormPath)
	paths := []string{"/hello", "/enroll", "/config", "/status", "/rotate", "/device", "/other", ""}
	empty := func(r request) {
		t.Helper()
		if a := w.call(r); a.status != 404 || len(a.body) != 0 {
			t.Errorf("%s %s with %.8q: %d %s", r.method, r.path, r.auth, a.status, a.body)
		}
	}
	for _, path := range paths {
		for _, method := range []string{"GET", "POST", "DELETE", "HEAD", "OPTIONS"} {
			empty(request{method: method, path: path})
			empty(request{method: method, path: path, auth: "a proxy's own login"})
			empty(request{method: method, path: path, auth: "kdd_short"})
			empty(request{method: method, path: path, auth: "kde_short"})
			empty(request{method: method, path: path, auth: profile})
			empty(request{method: method, path: path, header: map[string]string{"Authorization": "Basic a2RkXzp4"}})
			empty(request{method: method, path: path, header: map[string]string{"Kudurru-Check": "1798185600.oKGio6SlpqeoqaqrrK2urw.AAAA"}})
		}
	}
	empty(request{method: "GET", path: "/other", auth: m.credential})
	empty(request{method: "POST", path: "/enroll", auth: m.credential, body: m.request(deviceproto.ActivationToken)})
	empty(request{method: "GET", path: "/config", auth: w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})})
	// The check header opens /hello only.
	empty(request{method: "GET", path: "/config", header: map[string]string{"Kudurru-Check": deviceproto.SignCheck(deviceproto.CheckKey(specKey), specTime)}})
	w.wait(61 * time.Second)
	empty(request{method: "GET", path: "/hello", header: map[string]string{"Kudurru-Check": deviceproto.SignCheck(deviceproto.CheckKey(specKey), specTime)}})

	// While devices are off, a good credential and a good token are nothing either.
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	w.configure(func(c *config.Config) { c.Devices.Enabled = false; c.Devices.Enrollment.Browser = true })
	for _, path := range paths {
		empty(request{method: "GET", path: path, auth: m.credential})
		empty(request{method: "GET", path: path, auth: token})
		empty(request{method: "POST", path: path, body: m.request(deviceproto.ActivationBrowser)})
	}
}

// TestErrorBodies has a case for every row of dev-docs/device-agent.md 5.10.
func TestErrorBodies(t *testing.T) {
	enroll := func(m *machine, token string) request {
		return request{method: "POST", path: "/enroll", auth: token, body: m.request(deviceproto.ActivationToken)}
	}
	single := devicev1.DeviceTokenSpec{MaxUses: 1}
	for _, tc := range []struct {
		name   string
		status int
		key    deviceproto.ErrorKey
		ask    func(w *world) request
	}{
		{"invalid body", 400, "invalid", func(w *world) request {
			return request{method: "POST", path: "/enroll", auth: w.addToken(single), body: `{"credential":{}}`}
		}},
		{"unknown field", 400, "invalid", func(w *world) request {
			return request{method: "POST", path: "/status", auth: w.enrolled("a", single).credential, body: strings.Replace(specStatus, `"strict"`, `"script":"x","strict"`, 1)}
		}},
		{"form post", 400, "invalid", func(w *world) request {
			r := enroll(newMachine("a"), w.addToken(single))
			r.header = map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
			return r
		}},
		{"text post with a browser enrollment", 400, "invalid", func(w *world) request {
			w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
			return request{method: "POST", path: "/enroll", body: newMachine("a").request(deviceproto.ActivationBrowser), header: map[string]string{"Content-Type": "text/plain"}}
		}},
		{"no content type", 400, "invalid", func(w *world) request {
			return request{method: "POST", path: "/status", auth: w.enrolled("a", single).credential, body: specStatus, header: map[string]string{"Content-Type": ""}}
		}},
		{"browser activation with a token", 400, "invalid", func(w *world) request {
			w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
			r := enroll(newMachine("a"), w.addToken(single))
			r.body = newMachine("a").request(deviceproto.ActivationBrowser)
			return r
		}},
		{"token activation without a token", 400, "invalid", func(w *world) request {
			w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
			return enroll(newMachine("a"), "")
		}},
		{"no format", 400, "format_unsupported", func(w *world) request {
			return request{method: "GET", path: "/config", auth: w.enrolled("a", single).credential, header: map[string]string{"Kudurru-Agent-Format": ""}}
		}},
		{"newer format", 400, "format_unsupported", func(w *world) request {
			r := enroll(newMachine("a"), w.addToken(single))
			r.header = map[string]string{"Kudurru-Agent-Format": "2"}
			return r
		}},
		{"malformed format", 400, "format_unsupported", func(w *world) request {
			return request{method: "POST", path: "/rotate", auth: w.enrolled("a", single).credential, body: specRotate, header: map[string]string{"Kudurru-Agent-Format": "+1"}}
		}},
		{"unknown token at hello", 401, "enrollment_token_invalid", func(*world) request {
			return request{method: "GET", path: "/hello", auth: specToken}
		}},
		{"unknown token", 401, "enrollment_token_invalid", func(*world) request { return enroll(newMachine("a"), specToken) }},
		{"wrong secret", 401, "enrollment_token_invalid", func(w *world) request {
			good := w.addToken(single)
			return enroll(newMachine("a"), good[:17]+specToken[17:])
		}},
		{"expired token", 401, "enrollment_token_expired", func(w *world) request {
			token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ExpiresAt: after(time.Hour)})
			w.wait(time.Hour)
			return enroll(newMachine("a"), token)
		}},
		{"used token", 401, "enrollment_token_used", func(w *world) request {
			token := w.addToken(single)
			w.enroll(newMachine("a"), token).want(201, "")
			return enroll(newMachine("b"), token)
		}},
		{"unknown device", 401, "device_unknown", func(*world) request { return request{method: "GET", path: "/config", auth: specFirst} }},
		{"wrong secret of a device", 401, "device_unknown", func(w *world) request {
			good := w.enrolled("a", single).credential
			return request{method: "GET", path: "/hello", auth: good[:17] + specFirst[17:]}
		}},
		{"license", 402, "license_required", func(w *world) request { w.seats = 0; return enroll(newMachine("a"), w.addToken(single)) }},
		{"pending config", 403, "device_pending", func(w *world) request {
			return request{method: "GET", path: "/config", auth: w.enrolled("a", devicev1.DeviceTokenSpec{RequireApproval: true}).credential}
		}},
		{"pending status", 403, "device_pending", func(w *world) request {
			return request{method: "POST", path: "/status", auth: w.enrolled("a", devicev1.DeviceTokenSpec{RequireApproval: true}).credential, body: specStatus}
		}},
		{"pending rotate", 403, "device_pending", func(w *world) request {
			return request{method: "POST", path: "/rotate", auth: w.enrolled("a", devicev1.DeviceTokenSpec{RequireApproval: true}).credential, body: specRotate}
		}},
		{"disabled config", 403, "device_disabled", func(w *world) request {
			return request{method: "GET", path: "/config", auth: w.disabled("a").credential}
		}},
		{"disabled leave", 403, "device_disabled", func(w *world) request {
			return request{method: "DELETE", path: "/device", auth: w.disabled("a").credential}
		}},
		{"expired credential", 403, "device_expired", func(w *world) request { return request{method: "GET", path: "/config", auth: w.rotatedOut("a")} }},
		{"expired credential leaves", 403, "device_expired", func(w *world) request { return request{method: "DELETE", path: "/device", auth: w.rotatedOut("a")} }},
		{"protected", 403, "device_protected", func(w *world) request {
			w.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "field"}, Spec: v1alpha1.ClientGroupSpec{Devices: &v1alpha1.DeviceSettings{Protected: true}}})
			return request{method: "DELETE", path: "/device", auth: w.enrolled("a", devicev1.DeviceTokenSpec{Group: "default/field"}).credential}
		}},
		{"wrong method", 405, "", func(w *world) request {
			return request{method: "POST", path: "/config", auth: w.enrolled("a", single).credential}
		}},
		{"credential conflict", 409, "credential_conflict", func(w *world) request {
			return enroll(w.enrolled("a", single), w.addToken(single))
		}},
		{"rotation conflict", 409, "credential_conflict", func(w *world) request {
			a, b := w.enrolled("a", single), w.enrolled("b", single)
			w.age()
			return request{method: "POST", path: "/rotate", auth: a.credential, body: deviceproto.RotateRequest{Credential: b.request("token").Credential}}
		}},
		{"rotation not due", 409, "rotation_not_due", func(w *world) request {
			return request{method: "POST", path: "/rotate", auth: w.enrolled("a", single).credential, body: specRotate}
		}},
		{"too large", 413, "too_large", func(w *world) request {
			return request{method: "POST", path: "/status", auth: w.enrolled("a", single).credential, body: specStatus + strings.Repeat(" ", deviceproto.MaxStatusBytes)}
		}},
		{"too large enrollment", 413, "too_large", func(w *world) request {
			return request{method: "POST", path: "/enroll", auth: w.addToken(single), body: specEnroll + strings.Repeat(" ", deviceproto.MaxRequestBytes)}
		}},
		{"rate", 429, "rate_limited", func(w *world) request {
			r := request{method: "GET", path: "/config", auth: w.enrolled("a", single).credential}
			for range deviceproto.RequestsPerDeviceMinute {
				w.call(r).want(200, "")
			}
			return r
		}},
		{"read only", 503, "read_only", func(w *world) request { w.readOnly(); return enroll(newMachine("a"), specToken) }},
		{"read only rotate", 503, "read_only", func(w *world) request {
			m := w.enrolled("a", single)
			w.readOnly()
			return request{method: "POST", path: "/rotate", auth: m.credential, body: specRotate}
		}},
		{"read only leave", 503, "read_only", func(w *world) request {
			m := w.enrolled("a", single)
			w.readOnly()
			return request{method: "DELETE", path: "/device", auth: m.credential}
		}},
		{"no endpoint", 503, "unavailable", func(w *world) request {
			m := w.enrolled("a", single)
			w.configure(func(c *config.Config) { c.Devices.Endpoints = nil })
			return request{method: "GET", path: "/config", auth: m.credential}
		}},
		{"no endpoint at the enrollment", 503, "unavailable", func(w *world) request {
			w.configure(func(c *config.Config) { c.Devices.Endpoints = nil })
			return enroll(newMachine("a"), w.addToken(single))
		}},
		{"unavailable", 503, "unavailable", failing(503, "unavailable")},
		{"generation pending", 503, "generation_pending", failing(503, "generation_pending")},
		{"completion unknown", 503, "completion_unknown", failing(503, "completion_unknown")},
		{"no primary", 503, "unavailable", failing(503, "primary_required")},
		{"internal", 500, "internal", func(w *world) request {
			w.runErr = errors.New("a secret detail")
			return enroll(newMachine("a"), w.addToken(single))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			a := w.call(tc.ask(w)).want(tc.status, tc.key)
			if tc.key == "" {
				if len(a.body) != 0 || a.header.Get("Allow") != "GET" {
					t.Errorf("body %s, Allow %q", a.body, a.header.Get("Allow"))
				}
				return
			}
			if a.header.Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type %q", a.header.Get("Content-Type"))
			}
			if strings.Contains(string(a.body), "secret detail") {
				t.Errorf("a cause from inside: %s", a.body)
			}
			if tc.status == 402 {
				equalJSON(t, a.body, `{"error":{"key":"license_required","message":"this server cannot enroll another device; ask its administrator"}}`)
			}
		})
	}
	// Every key has a text, and none a number an agent must not see.
	for key, info := range messages {
		if key.Status() == 0 || info.Message == "" || strings.ContainsAny(info.Message, "0123456789") {
			t.Errorf("%s: %+v", key, info)
		}
	}
}

func failing(status int, key string) func(w *world) request {
	return func(w *world) request {
		w.runErr = api.DeviceError(status, key, "a secret detail", "a secret detail", 7*time.Second)
		return request{method: "POST", path: "/enroll", auth: w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1}), body: newMachine("a").request(deviceproto.ActivationToken)}
	}
}

func (w *world) readOnly() {
	w.options.ReadOnly = true
	w.serve()
}

// disabled enrolls a machine and disables it.
func (w *world) disabled(host string) *machine {
	w.t.Helper()
	m := w.enrolled(host, devicev1.DeviceTokenSpec{})
	d := w.device(m.deviceID())
	d.Spec.State = devicev1.StateDisabled
	w.add(d)
	return m
}

// age makes every credential due.
func (w *world) age() {
	w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(24 * time.Hour) })
	w.wait(24 * time.Hour)
}

func (w *world) rotate(m *machine, next string) answer {
	w.t.Helper()
	p, _ := devicecred.FromHeaderValue(next)
	return w.call(request{method: "POST", path: "/rotate", auth: m.credential, body: deviceproto.RotateRequest{Credential: deviceproto.NewCredential{ID: p.ID, SHA256: devicecred.Hash(next)}}})
}

// rotatedOut returns a credential that was replaced and has expired.
func (w *world) rotatedOut(host string) string {
	w.t.Helper()
	m := w.enrolled(host, devicev1.DeviceTokenSpec{})
	w.age()
	w.rotate(m, specSecond).want(200, "")
	w.wait(deviceproto.RotationOverlapSeconds*time.Second - time.Second)
	w.config(m).want(200, "")
	w.wait(time.Second)
	return m.credential
}

// TestHelloStates: hello answers a credential in every state, and a token that is used
// up or has expired; otherwise a repeated enrollment would fail before it is recognized.
func TestHelloStates(t *testing.T) {
	w := newWorld(t)
	used := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ExpiresAt: after(time.Hour)})
	w.enroll(newMachine("a"), used).want(201, "")
	expired := w.rotatedOut("b") // two days later
	for name, auth := range map[string]string{
		"used and expired token": used,
		"pending":                w.enrolled("c", devicev1.DeviceTokenSpec{RequireApproval: true}).credential,
		"disabled":               w.disabled("d").credential,
		"expired credential":     expired,
	} {
		if a := w.call(request{method: "GET", path: "/hello", auth: auth, header: map[string]string{"Kudurru-Agent-Format": ""}}); a.status != 200 {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
	// Two Authorization headers are malformed, whatever they hold.
	r, _ := http.NewRequest("GET", deviceproto.BasePath+"/hello", nil)
	r.Header["Authorization"] = []string{"Bearer " + used, "Bearer " + used}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, r)
	if rec.Code != 404 || rec.Body.Len() != 0 {
		t.Errorf("two headers: %d %s", rec.Code, rec.Body)
	}
}

// TestRepeatedEnrollment: a request that is sent again after its success takes neither a
// seat nor a use, also when the token has expired or is used up.
func TestRepeatedEnrollment(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.seats = 1
		m := newMachine("Danas Laptop")
		token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ExpiresAt: after(time.Hour)})
		first := w.enroll(m, token).enrolled(201)
		commits := w.committed()
		for _, d := range []time.Duration{0, time.Minute, 2 * time.Hour} {
			w.wait(d)
			if again := w.enroll(m, token).enrolled(200); again.Device != first.Device || again.Config.Tag != first.Config.Tag {
				t.Errorf("after %s: %+v", d, again)
			}
		}
		id, _, _ := devicecred.ParseToken(token)
		if got := w.token(id); got.Spec.Uses != 1 || got.Spec.LastDevice != m.deviceID() {
			t.Errorf("token %+v", got.Spec)
		}
		if len(w.devices()) != 1 || w.committed() != commits {
			t.Errorf("%d devices, %d commits after the first enrollment", len(w.devices()), w.committed()-commits)
		}
		// The same with a token that can be used again.
		w.seats = 5
		many := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 0})
		n := newMachine("other")
		w.enroll(n, many).want(201, "")
		w.enroll(n, many).want(200, "")
		id, _, _ = devicecred.ParseToken(many)
		if got := w.token(id); got.Spec.Uses != 1 {
			t.Errorf("%d uses", got.Spec.Uses)
		}
	})
}

// TestBrokenOffEnrollment: on Kubernetes the token is charged before the device exists.
// The repeated request completes the enrollment and is not charged again.
func TestBrokenOffEnrollment(t *testing.T) {
	w := newWorld(t)
	w.kube = true
	m, token := newMachine("a"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	id, _, _ := devicecred.ParseToken(token)
	w.broken = func(write string) error {
		if strings.HasPrefix(write, "apply Device/") {
			return errors.New("the process ends here")
		}
		return nil
	}
	w.enroll(m, token).want(500, "internal")
	if w.token(id).Spec.Uses != 1 || len(w.devices()) != 0 {
		t.Fatalf("token %+v, %d devices", w.token(id).Spec, len(w.devices()))
	}
	w.broken = nil
	// Nobody else profits from it.
	w.enroll(newMachine("b"), token).want(401, "enrollment_token_used")
	w.enroll(m, token).want(201, "")
	w.enroll(m, token).want(200, "")
	if w.token(id).Spec.Uses != 1 || len(w.devices()) != 1 {
		t.Errorf("token %+v, %d devices", w.token(id).Spec, len(w.devices()))
	}
}

// TestConflictRunsAgain: a command that meets another writer starts from nothing.
func TestConflictRunsAgain(t *testing.T) {
	w := newWorld(t)
	w.kube = true
	m, token := newMachine("a"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	left := 3
	w.broken = func(write string) error {
		if strings.HasPrefix(write, "apply Device/") && left > 0 {
			left--
			return store.ErrConflict
		}
		return nil
	}
	w.enroll(m, token).want(201, "")
	id, _, _ := devicecred.ParseToken(token)
	if w.token(id).Spec.Uses != 1 || len(w.devices()) != 1 {
		t.Errorf("token %+v, %d devices", w.token(id).Spec, len(w.devices()))
	}
	left = 10
	w.enroll(newMachine("b"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})).want(503, "unavailable")
}

// TestParallelEnrollments: 20 machines at the same time and 5 seats give 5 devices.
func TestParallelEnrollments(t *testing.T) {
	w := newWorld(t)
	w.seats = 5
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 0})
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[int]int{}
	for i := range byte(20) {
		wg.Go(func() {
			m := newMachine("laptop")
			m.id, m.from = fmt.Sprint(i), netip.AddrFrom4([4]byte{192, 0, 2, i})
			a := w.enroll(m, token)
			mu.Lock()
			defer mu.Unlock()
			got[a.status]++
		})
	}
	wg.Wait()
	names := map[string]bool{}
	for _, d := range w.devices() {
		names[d.Spec.Name] = true
	}
	if got[201] != 5 || got[402] != 15 || len(w.devices()) != 5 || len(names) != 5 {
		t.Errorf("answers %v, devices %v", got, names)
	}
}

// TestNames are the rules of 5.9.2.
func TestNames(t *testing.T) {
	for host, want := range map[string]string{
		"Danas Laptop": "danas-laptop", "--A__b..C--": "a-b-c", "": "device", "\u00c4\u00d6\u00dc": "device", "M\u00fcller PC": "m-ller-pc",
		strings.Repeat("a", 60): strings.Repeat("a", 40), strings.Repeat("a", 39) + " b": strings.Repeat("a", 39), "10": "10",
	} {
		if got := slug(host); got != want || !deviceproto.ValidName(got) {
			t.Errorf("slug(%q) = %q, want %q", host, got, want)
		}
	}
	w := newWorld(t)
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 0})
	long := strings.Repeat("x", 38) + "-y"
	for i, want := range []string{"laptop", "laptop-2", "laptop-3"} {
		m := newMachine("Laptop")
		m.id = fmt.Sprint(i)
		if r := w.enroll(m, token).enrolled(201); r.Device.Name != want || r.Device.DisplayName != "Laptop" {
			t.Errorf("device %+v, want %s", r.Device, want)
		}
	}
	for _, want := range []string{long, strings.Repeat("x", 38) + "-2"} {
		m := newMachine(long)
		m.id = want
		if r := w.enroll(m, token).enrolled(201); r.Device.Name != want {
			t.Errorf("name %s, want %s", r.Device.Name, want)
		}
	}
	m := newMachine(strings.Repeat("\u00e4", 255))
	if r := w.enroll(m, token).enrolled(201); r.Device.DisplayName != strings.Repeat("\u00e4", 128) || r.Device.Name != "device" {
		t.Errorf("device %+v", r.Device)
	}
}

// TestLicenseStates covers the rows of dev-docs/device-agent.md 10.3 that a machine or an
// administrator can reach here. licensed says what a valid license gives, lapsed what
// remains without one.
func TestLicenseStates(t *testing.T) {
	ctx := context.Background()
	group := "default/default"
	for _, tc := range []struct {
		name                   string
		licensed, full, lapsed bool
		do                     func(w *world, m *machine, pending string) error
	}{
		{"config", true, true, true, func(w *world, m *machine, _ string) error { return w.config(m).problem() }},
		{"status", true, true, true, func(w *world, m *machine, _ string) error {
			return w.call(request{method: "POST", path: "/status", auth: m.credential, body: specStatus}).problem()
		}},
		{"rotate", true, true, true, func(w *world, m *machine, _ string) error {
			w.age()
			return w.rotate(m, specSecond).problem()
		}},
		{"leave", true, true, true, func(w *world, m *machine, _ string) error {
			return w.call(request{method: "DELETE", path: "/device", auth: m.credential}).problem()
		}},
		{"reads", true, true, true, func(w *world, m *machine, _ string) error {
			_, a := w.service.ListDevices(ctx, api.DeviceFilter{})
			_, b := w.service.GetDevice(ctx, m.deviceID())
			_, c := w.service.ListDeviceTokens(ctx)
			_, d := w.service.DeviceSetup(ctx, "")
			_, e := w.service.RemovalCode(ctx, m.deviceID())
			return errors.Join(a, b, c, d, e)
		}},
		{"edit", true, true, true, func(w *world, m *machine, _ string) error {
			d := w.device(m.deviceID())
			name := "renamed"
			_, err := w.service.UpdateDevice(ctx, d.Name, api.DeviceUpdate{UID: string(d.UID), ResourceVersion: d.ResourceVersion, Name: &name, Group: &group})
			return err
		}},
		{"disable and enable", true, true, true, func(w *world, m *machine, _ string) error {
			var errs error
			for _, action := range []string{"disable", "enable"} {
				d := w.device(m.deviceID())
				p, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: action, Items: []api.DeviceBatchItem{{ID: d.Name, UID: string(d.UID)}}}, admin)
				errs = errors.Join(errs, err)
				if err == nil && len(p.Processed.Errors) > 0 {
					errs = errors.Join(errs, errors.New(p.Processed.Errors[0].Error))
				}
			}
			return errs
		}},
		{"revoke", true, true, true, func(w *world, m *machine, _ string) error { return w.service.RevokeDevice(ctx, m.deviceID()) }},
		{"delete a token", true, true, true, func(w *world, _ *machine, _ string) error {
			w.addTokenWire(specToken, devicev1.DeviceTokenSpec{MaxUses: 1})
			return w.service.DeleteDeviceToken(ctx, specTokenID)
		}},
		{"enroll again", true, true, true, func(w *world, m *machine, _ string) error {
			made, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: m.deviceID()}, admin)
			if err != nil {
				return err
			}
			return w.enroll(newMachine("a"), made.Secret).problem()
		}},
		{"create a token", true, true, false, func(w *world, _ *machine, _ string) error {
			_, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{}, admin)
			return err
		}},
		{"enroll", true, false, false, func(w *world, _ *machine, _ string) error {
			return w.enroll(newMachine("b"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})).problem()
		}},
		{"approve", true, false, false, func(w *world, _ *machine, pending string) error {
			_, err := w.service.ApproveDevice(ctx, pending, api.DeviceApproval{UID: string(w.device(pending).UID)}, admin)
			return err
		}},
		{"activate", true, false, false, func(w *world, _ *machine, _ string) error {
			_, err := w.service.ActivateDevice(ctx, "BBBB-BBBB", admin)
			return err
		}},
		{"profile", true, false, false, func(w *world, _ *machine, _ string) error {
			w.configure(func(c *config.Config) {
				c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "web", DNS: "https://dns.home.example/dns-query", Trust: "webpki", Scope: "public"}}
			})
			_, err := w.service.CreateDeviceProfile(ctx, api.DeviceProfileRequest{DisplayName: "Phone", Platform: "apple", Endpoint: "web"}, admin)
			return err
		}},
		{"enroll with approval", true, true, false, func(w *world, _ *machine, _ string) error {
			return w.enroll(newMachine("b"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, RequireApproval: true})).problem()
		}},
		{"start a browser enrollment", true, true, false, func(w *world, _ *machine, _ string) error {
			return w.enroll(newMachine("b"), "").problem()
		}},
	} {
		for state, want := range map[string]bool{"licensed": tc.licensed, "full": tc.full, "lapsed": tc.lapsed} {
			t.Run(tc.name+"/"+state, func(t *testing.T) {
				w := newWorld(t)
				w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
				m := w.enrolled("a", devicev1.DeviceTokenSpec{})
				pending := w.enrolled("p", devicev1.DeviceTokenSpec{RequireApproval: true}).deviceID()
				w.code(newMachine("c"), "BBBBBBBB")
				switch state {
				case "full":
					w.seats = 1
				case "lapsed":
					// What a cluster with a lapsed key looks like: no feature, and too many nodes.
					w.seats, w.nodes = 0, fmt.Errorf("%w: the cluster has 7 nodes and the license allows 1", license.ErrNodeLimit)
					if tc.lapsed && !slices.Contains([]string{"revoke", "delete a token", "config", "status", "rotate", "leave", "reads", "enroll again"}, tc.name) {
						w.nodes = nil // open only while the number of nodes is right
					}
				}
				err := tc.do(w, m, pending)
				if want {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), "license_required") {
					t.Fatalf("got %v, want license_required", err)
				}
			})
		}
	}
}

// problem is the error of an answer, and nil for a success. A refusal for the license
// must not tell a machine a number.
func (a answer) problem() error {
	a.t.Helper()
	if a.status < 400 {
		return nil
	}
	if a.status == 402 && strings.ContainsAny(string(a.body), "0123456789") {
		a.t.Errorf("a number in the answer to a machine: %s", a.body)
	}
	return fmt.Errorf("%d %s", a.status, a.body)
}

// code starts a browser enrollment with a code of our own.
func (w *world) code(m *machine, code string) string {
	w.t.Helper()
	err := w.Run(context.Background(), Command{}, func(ctx context.Context, tx Tx) error {
		_, err := w.service.RunAgent(ctx, tx, AgentCommand{Enroll: &EnrollCommand{
			CodeSHA256: deviceproto.ActivationDigest(code), Format: 1, Request: m.request(deviceproto.ActivationBrowser), Source: m.from,
		}})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return code
}

// TestRefusedLicense: the numbers go to the audit trail and the log.
func TestRefusedLicense(t *testing.T) {
	w := newWorld(t)
	w.seats = 1
	w.enrolled("a", devicev1.DeviceTokenSpec{})
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 0})
	for range 3 {
		w.enroll(newMachine("b"), token).want(402, "license_required")
	}
	w.wait(time.Hour)
	w.enroll(newMachine("b"), token).want(402, "license_required")
	if got := w.actions(); !slices.Equal(got, []string{"device.enroll", "device.enroll-refused", "device.enroll-refused"}) {
		t.Fatalf("audit actions %v: one per source and hour is wanted", got)
	}
	first, second := w.audits[1], w.audits[2]
	if !strings.Contains(first.Reason, "1 devices are enrolled and the license (state active) allows 1") || first.Result != "denied" || first.Actor.Kind != "device-token" {
		t.Errorf("event %+v", first)
	}
	if !strings.Contains(second.Reason, "2 more refused enrollments") {
		t.Errorf("the refusals between the events are lost: %q", second.Reason)
	}
	if !strings.Contains(w.log.String(), "allows 1") {
		t.Errorf("the log does not name the numbers: %s", w.log.String())
	}
	// The same over the limit of the nodes.
	w.seats, w.nodes = 5, fmt.Errorf("%w: 7 nodes", license.ErrNodeLimit)
	w.enroll(newMachine("b"), token).want(402, "license_required")
}

// TestReplaceSameMachine: a reimaged laptop takes the place of its old record, also when
// the license is full, and gets nothing from it but the name.
func TestReplaceSameMachine(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.seats = 2
		w.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "kids"}})
		old := w.enrolled("Laptop", devicev1.DeviceTokenSpec{Group: "default/kids", Owner: "dana"})
		w.enrolled("other", devicev1.DeviceTokenSpec{})
		again := newMachine("Laptop")
		w.enroll(again, w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})).want(402, "license_required")
		r := w.enroll(again, w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ReplaceSameMachine: true})).enrolled(201)
		if r.Device.Name != "laptop" || r.Device.ID != again.deviceID() || len(w.devices()) != 2 {
			t.Errorf("device %+v of %d", r.Device, len(w.devices()))
		}
		if d := w.device(again.deviceID()); d.Spec.Group != "default/default" || d.Spec.Owner != "" {
			t.Errorf("the new record has the group or owner of the old one: %+v", d.Spec)
		}
		w.config(old).want(401, "device_unknown")
		if !slices.Contains(w.actions(), "device.replace") {
			t.Errorf("audit actions %v", w.actions())
		}

		// Another platform is another machine; so is another machine ID.
		other := newMachine("Laptop")
		other.platform = "windows"
		w.enroll(other, w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ReplaceSameMachine: true})).want(402, "license_required")

		// With approval the old record stays until then.
		third := newMachine("Laptop")
		if r := w.enroll(third, w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ReplaceSameMachine: true, RequireApproval: true})).enrolled(201); r.Device.Name != "laptop-2" {
			t.Errorf("pending device %+v", r.Device)
		}
		w.config(again).want(200, "")
		info, err := w.service.ApproveDevice(context.Background(), third.deviceID(), api.DeviceApproval{UID: string(w.device(third.deviceID()).UID)}, admin)
		if err != nil {
			t.Fatal(err)
		}
		if info.Name != "laptop" || info.ApprovedBy != "admin" || info.State != "active" || len(w.devices()) != 2 {
			t.Errorf("approved %+v", info)
		}
		if len(w.device(third.deviceID()).Annotations) != 1 { // the manager
			t.Errorf("annotations %v", w.device(third.deviceID()).Annotations)
		}
		w.config(again).want(401, "device_unknown")
		w.config(third).want(200, "")
	})
}

// TestReplaceSameMachineKeepsADisabledDevice: a new enrollment of a machine never removes
// the record that an administrator disabled, neither at once nor at an approval. The new
// device enrolls beside it, or waits for a free seat.
func TestReplaceSameMachineKeepsADisabledDevice(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.seats = 1
		old := w.enrolled("Laptop", devicev1.DeviceTokenSpec{Owner: "dana"})
		if _, err := w.service.UpdateDevice(context.Background(), old.deviceID(), api.DeviceUpdate{
			UID: string(w.device(old.deviceID()).UID), ResourceVersion: w.device(old.deviceID()).ResourceVersion, State: ptr("disabled"),
		}); err != nil {
			t.Fatal(err)
		}
		kept := func() {
			t.Helper()
			if d := w.device(old.deviceID()); d == nil || d.Spec.State != devicev1.StateDisabled {
				t.Fatalf("the disabled device is gone or usable: %+v", d)
			}
			w.config(old).want(403, "device_disabled")
			if slices.Contains(w.actions(), "device.replace") {
				t.Fatalf("audit actions %v", w.actions())
			}
		}

		// Its seat stays taken.
		token := w.addToken(devicev1.DeviceTokenSpec{ReplaceSameMachine: true})
		again := newMachine("Laptop")
		w.enroll(again, token).want(402, "license_required")
		kept()

		w.seats = 2
		if r := w.enroll(again, token).enrolled(201); r.Device.Name != "laptop-2" || r.Device.ID != again.deviceID() {
			t.Errorf("the new device is %+v", r.Device)
		}
		kept()
		w.config(again).want(200, "")

		// With approval the records are compared only then: the active one leaves, the
		// disabled one stays.
		third := newMachine("Laptop")
		w.enroll(third, w.addToken(devicev1.DeviceTokenSpec{ReplaceSameMachine: true, RequireApproval: true})).enrolled(201)
		info, err := w.service.ApproveDevice(context.Background(), third.deviceID(), api.DeviceApproval{UID: string(w.device(third.deviceID()).UID)}, admin)
		if err != nil {
			t.Fatal(err)
		}
		if info.Name != "laptop-2" || len(w.devices()) != 2 {
			t.Errorf("approved as %q beside %d devices", info.Name, len(w.devices()))
		}
		if d := w.device(old.deviceID()); d == nil || d.Spec.State != devicev1.StateDisabled {
			t.Errorf("the approval touched the disabled device: %+v", d)
		}
	})
}

// TestRevokedStaysOut: the token remembers the credential that used it last, so that a
// repeated request is recognized. After a revocation, a departure or a replacement it
// must have forgotten it.
func TestRevokedStaysOut(t *testing.T) {
	ctx := context.Background()
	for name, remove := range map[string]func(w *world, m *machine){
		"revoked": func(w *world, m *machine) {
			if err := w.service.RevokeDevice(ctx, m.deviceID()); err != nil {
				w.t.Fatal(err)
			}
		},
		"revoked in a batch": func(w *world, m *machine) {
			d := w.device(m.deviceID())
			if _, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: "revoke", Items: []api.DeviceBatchItem{{ID: d.Name, UID: string(d.UID)}}}, admin); err != nil {
				w.t.Fatal(err)
			}
		},
		"left": func(w *world, m *machine) {
			if a := w.call(request{method: "DELETE", path: "/device", auth: m.credential}); a.status != 204 {
				w.t.Fatalf("%d %s", a.status, a.body)
			}
		},
		"replaced": func(w *world, _ *machine) {
			w.enroll(newMachine("a"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ReplaceSameMachine: true})).want(201, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			both(t, func(t *testing.T, w *world) {
				token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
				m := newMachine("a")
				w.enroll(m, token).want(201, "")
				remove(w, m)
				if !slices.Contains(w.forgot, m.deviceID()) && name != "replaced" {
					t.Error("the status registry was not told")
				}
				w.enroll(m, token).want(401, "enrollment_token_used")
			})
		})
	}
}

// TestEnrollAgain is a token for an existing device: all credentials are replaced at
// once and everything else stays.
func TestEnrollAgain(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.seats = 1
		first := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, Owner: "dana"})
		old := newMachine("Laptop")
		w.enroll(old, first).want(201, "")
		id := old.deviceID()

		link := func() string {
			made, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: id}, admin)
			if err != nil {
				t.Fatal(err)
			}
			if made.MaxUses != 1 || made.Device != id || made.Group != "" {
				t.Errorf("token %+v", made.DeviceTokenInfo)
			}
			return made.Secret
		}
		next, token := newMachine("Renamed"), link()
		r := w.enroll(next, token).enrolled(200)
		if r.Device.ID != id || r.Device.Name != "laptop" || r.Device.DisplayName != "Laptop" || r.Config.Device.ID != id {
			t.Errorf("reply %+v", r)
		}
		if again := w.enroll(next, token).enrolled(200); again.Device != r.Device {
			t.Errorf("the same request again: %+v", again.Device)
		}
		d := w.device(id)
		if d.Spec.Owner != "dana" || len(d.Spec.Credentials) != 1 || len(w.devices()) != 1 {
			t.Errorf("device %+v", d.Spec)
		}
		w.config(old).want(401, "device_unknown")
		w.config(next).want(200, "")
		w.enroll(newMachine("thief"), token).want(401, "enrollment_token_used")

		// The answer to a copied credential is a new link. The copy must not come back
		// through the link that brought it, although that token remembers it.
		third := newMachine("Renamed")
		w.enroll(third, link()).want(200, "")
		w.enroll(next, token).want(401, "enrollment_token_used")
		w.enroll(old, first).want(401, "enrollment_token_used")
		w.config(third).want(200, "")

		// Revoked: the link leads nowhere.
		late := link()
		if err := w.service.RevokeDevice(ctx, id); err != nil {
			t.Fatal(err)
		}
		w.enroll(newMachine("Renamed"), late).want(401, "enrollment_token_invalid")
		w.enroll(third, late).want(401, "enrollment_token_invalid")
	})
}

// TestRotationNotDue changes nothing and commits nothing: a thief of a credential could
// otherwise move the device to a secret of his own.
func TestRotationNotDue(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		m := w.enrolled("a", devicev1.DeviceTokenSpec{})
		before, commits := w.device(m.deviceID()), w.committed()
		check := func(when string) {
			t.Helper()
			w.rotate(m, specSecond).want(409, "rotation_not_due")
			if d := w.device(m.deviceID()); d.ResourceVersion != before.ResourceVersion || w.committed() != commits {
				t.Errorf("%s: something was committed", when)
			}
		}
		check("without a maximum age")
		w.wait(1000 * time.Hour)
		check("long after, without a maximum age")
		w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(1002 * time.Hour) })
		check("two hours too early")
		w.wait(time.Hour)
		if a := w.config(m).want(200, ""); !strings.Contains(string(a.body), `"rotate":false`) {
			t.Errorf("config %s", a.body)
		}
		w.rotate(m, specSecond).want(200, "") // the tolerance of one hour
		before, commits = w.device(m.deviceID()), w.committed()
		if len(before.Spec.Credentials) != 2 {
			t.Fatalf("credentials %+v", before.Spec.Credentials)
		}
		// The replaced credential works for a day and cannot rotate again.
		w.config(m).want(200, "")
		third, _ := devicecred.Generate(devicecred.FormHeader)
		w.rotate(m, third).want(409, "rotation_not_due")
		if w.committed() != commits {
			t.Error("something was committed")
		}
	})
}

// TestRotations: at most four credentials, the oldest replaced one goes first, and the
// ID of the device stays.
func TestRotations(t *testing.T) {
	w := newWorld(t)
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	m := newMachine("a")
	w.enroll(m, token).want(201, "")
	id := m.deviceID()
	w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(time.Hour) }) // below the minimum, for the test
	all := []string{m.credential}
	for range 5 {
		w.wait(2 * time.Hour)
		next, _ := devicecred.Generate(devicecred.FormHeader)
		w.rotate(&machine{credential: all[len(all)-1]}, next).want(200, "")
		all = append(all, next)
	}
	for i, c := range all {
		status, key := 200, deviceproto.ErrorKey("")
		if i < len(all)-devicev1.MaxCredentials {
			status, key = 401, "device_unknown"
		}
		w.call(request{method: "GET", path: "/config", auth: c}).want(status, key)
	}
	if d := w.device(id); len(d.Spec.Credentials) != 4 {
		t.Errorf("credentials %+v", d.Spec.Credentials)
	}
	// The first credential is gone. Its ID is still that of the device.
	w.enroll(m, token).want(401, "enrollment_token_used")
	w.enroll(m, w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})).want(409, "credential_conflict")
}

// TestBrowserLimits: starts per minute and source, open ones per source and in total, and
// a lapsed one counts for nothing.
func TestBrowserLimits(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	start := func(from string) answer {
		m := newMachine("laptop")
		m.id, m.from = from+m.credential, netip.MustParseAddr(from)
		return w.enroll(m, "")
	}
	for range deviceproto.OpenBrowserPerSource {
		start("2001:db8::1").want(201, "")
	}
	a := start("2001:db8::ffff:1").want(429, "rate_limited") // the same /64
	if a.header.Get("Retry-After") != "600" {
		t.Errorf("Retry-After %s", a.header.Get("Retry-After"))
	}
	start("2001:db8:0:1::1").want(201, "")
	w.wait(deviceproto.ActivationSeconds * time.Second)
	start("2001:db8::1").want(201, "") // the five have expired

	// Per minute, whatever becomes of them.
	for range deviceproto.BrowserStartsPerMinute - 1 {
		start("2001:db8::1")
	}
	if a := start("2001:db8::1").want(429, "rate_limited"); a.header.Get("Retry-After") != "60" {
		t.Errorf("Retry-After %s", a.header.Get("Retry-After"))
	}

	// In total.
	w = newWorld(t)
	w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	for i := range devicev1.MaxPendingBrowser {
		start(fmt.Sprintf("192.0.2.%d", i)).want(201, "")
	}
	start("198.51.100.1").want(429, "rate_limited")
	// A token is not limited by them.
	w.enrolled("mine", devicev1.DeviceTokenSpec{RequireApproval: true})
	w.wait(deviceproto.ActivationSeconds * time.Second)
	start("198.51.100.1").want(201, "")
}

// TestStoreLimits are the limits of 4.1.
func TestStoreLimits(t *testing.T) {
	w := newWorld(t)
	w.seats = 1 << 20
	mk := func(i int, state devicev1.DeviceState) *devicev1.Device {
		d := &devicev1.Device{}
		d.Name = numberedID(i)
		d.Spec = devicev1.DeviceSpec{
			Name: fmt.Sprintf("d%d", i), Group: "default/default", State: state, Kind: "agent", Platform: "linux", EnrolledVia: "file",
			Credentials: []devicev1.DeviceCredential{{ID: d.Name, Form: "header", SHA256: strings.Repeat("0", 64)}},
		}
		return d
	}
	for i := range devicev1.MaxPending {
		w.add(mk(i, devicev1.StatePending))
	}
	w.enroll(newMachine("a"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, RequireApproval: true})).want(429, "rate_limited")
	w.enrolled("b", devicev1.DeviceTokenSpec{})
	for i := devicev1.MaxPending; i < devicev1.MaxDevices-1; i++ {
		w.add(mk(i, devicev1.StateActive))
	}
	if a := w.enroll(newMachine("c"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})).want(429, "rate_limited"); a.header.Get("Retry-After") != "600" {
		t.Errorf("Retry-After %s", a.header.Get("Retry-After"))
	}
	// A reimaged machine needs no room.
	w.enroll(newMachine("b"), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ReplaceSameMachine: true})).want(201, "")
}

func numberedID(i int) string {
	id := []byte("aaaaaaaaaaaa")
	for at := len(id) - 1; i > 0; at-- {
		id[at] = "abcdefghijklmnopqrstuvwxyz234567"[i%32]
		i /= 32
	}
	return string(id)
}

// TestFailureLimit: 10 failed enrollments per minute and source, which never keep a
// valid token out.
func TestFailureLimit(t *testing.T) {
	w := newWorld(t)
	bad := func(from netip.Addr) answer {
		m := newMachine("x")
		m.from = from
		return w.enroll(m, specToken)
	}
	for range deviceproto.FailedEnrollsPerMinute {
		bad(laptop).want(401, "enrollment_token_invalid")
	}
	commits := w.committed()
	if a := bad(laptop).want(429, "rate_limited"); a.header.Get("Retry-After") != "60" {
		t.Errorf("Retry-After %s", a.header.Get("Retry-After"))
	}
	w.call(request{method: "GET", path: "/hello", auth: specToken}).want(429, "rate_limited")
	w.enrolled("a", devicev1.DeviceTokenSpec{})
	bad(netip.MustParseAddr("192.0.2.1")).want(401, "enrollment_token_invalid")
	w.wait(time.Minute)
	bad(laptop).want(401, "enrollment_token_invalid")
	if n := w.committed() - commits; n > 2 {
		t.Errorf("%d commits", n)
	}

	// A token of somebody who fails with it is limited for him alone.
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ExpiresAt: after(0)})
	for range deviceproto.FailedEnrollsPerMinute {
		w.enroll(newMachine("a"), token).want(401, "enrollment_token_expired")
	}
	w.enroll(newMachine("a"), token).want(429, "rate_limited")
	w.enrolled("b", devicev1.DeviceTokenSpec{})

	// Many sources with invented tokens reach the store only so often.
	w = newWorld(t)
	status := map[int]int{}
	for i := range 2 * unknownTokensPerMinute {
		status[bad(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)})).status]++
	}
	if status[401] != unknownTokensPerMinute || status[429] != unknownTokensPerMinute {
		t.Errorf("answers %v", status)
	}
	w.enrolled("b", devicev1.DeviceTokenSpec{})
}

// TestStatusSpacing: one report per 30 seconds; a refused body does not use it up.
func TestStatusSpacing(t *testing.T) {
	w := newWorld(t)
	m, n := w.enrolled("a", devicev1.DeviceTokenSpec{}), w.enrolled("b", devicev1.DeviceTokenSpec{})
	report := func(m *machine, body string) answer {
		return w.call(request{method: "POST", path: "/status", auth: m.credential, body: body})
	}
	report(m, "{}").want(400, "invalid")
	report(m, specStatus).want(204, "")
	if a := report(m, specStatus).want(429, "rate_limited"); a.header.Get("Retry-After") != "30" {
		t.Errorf("Retry-After %s", a.header.Get("Retry-After"))
	}
	report(n, specStatus).want(204, "")
	w.wait(30 * time.Second)
	report(m, specStatus).want(204, "")
	e := w.status.Snapshot()
	if len(e) != 2 || e[0].Report == nil || e[0].Address != laptop.String() || len(e[0].Report.Gaps) != 1 {
		t.Errorf("registry %+v", e)
	}
}

// TestLastWord: an agent of a protected group is removed a moment after a report. Its last
// word is taken, once, because nobody sends it again.
func TestLastWord(t *testing.T) {
	w := newWorld(t)
	m := w.enrolled("a", devicev1.DeviceTokenSpec{})
	report := func(body string) answer {
		return w.call(request{method: "POST", path: "/status", auth: m.credential, body: body})
	}
	last := strings.Replace(specStatus, `"protection":"protected","reason":""`, `"protection":"unprotected","reason":"not_running"`, 1)
	report(specStatus).want(204, "")
	report(last).want(204, "")
	if e := w.status.Snapshot(); len(e) != 1 || e[0].Report == nil || e[0].Report.Reason != deviceproto.ReasonNotRunning {
		t.Errorf("registry %+v", e)
	}
	report(last).want(429, "rate_limited")
	report(specStatus).want(429, "rate_limited")
}

// TestSameConfigEverywhere: two nodes with the same key and settings write the same
// bytes and the same tag, with a protected group too.
func TestSameConfigEverywhere(t *testing.T) {
	a := newWorld(t)
	a.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "field"}, Spec: v1alpha1.ClientGroupSpec{Devices: &v1alpha1.DeviceSettings{
		Protected: true, FailMode: "closed", InternalDomains: []string{"corp.example"}, Notice: "Hello\nthere",
	}}})
	a.addTokenWire(specToken, devicev1.DeviceTokenSpec{MaxUses: 1, Group: "default/field"})
	a.call(request{method: "POST", path: "/enroll", auth: specToken, body: specEnroll}).want(201, "")

	b := newWorld(t)
	b.options.Node = "dns2"
	b.serve()
	for _, o := range a.stored {
		b.add(o)
	}
	b.wait(time.Hour)
	first := a.call(request{method: "GET", path: "/config", auth: specFirst}).want(200, "")
	second := b.call(request{method: "GET", path: "/config", auth: specFirst}).want(200, "")
	if string(first.body) != string(second.body) || first.header.Get("ETag") != second.header.Get("ETag") {
		t.Errorf("%s\n%s", first.body, second.body)
	}
	var cfg deviceproto.Config
	first.into(&cfg)
	// The vector of 5.12.
	if cfg.Policy.RemovalCodeHash != "v1$cf7fab26d1bd657fc771c7ee3b52bc94$4ae9c43afeb0ac2f471a1d2ba02dec6209bfb8f1760f04dde5752867f88f9fec" {
		t.Errorf("removalCodeHash %s", cfg.Policy.RemovalCodeHash)
	}
	if code, err := a.service.RemovalCode(context.Background(), specID); err != nil || code != "YQTPC-WDH5Z" {
		t.Errorf("removal code %s, %v", code, err)
	}
	if cfg.Logging.Notice != "Hello\nthere" || cfg.Policy.FailMode != "closed" || cfg.Policy.InternalDomains[0] != "corp.example" {
		t.Errorf("config %+v", cfg)
	}
}

// TestGroupFallback: a device whose group is gone or switched off gets the settings of
// default/default, as the policy index does it.
func TestGroupFallback(t *testing.T) {
	w := newWorld(t)
	add := func(name string, s v1alpha1.DeviceSettings, annotations map[string]string) {
		w.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, Annotations: annotations}, Spec: v1alpha1.ClientGroupSpec{Devices: &s}})
	}
	add("default", v1alpha1.DeviceSettings{Notice: "default"}, nil)
	add("off", v1alpha1.DeviceSettings{Notice: "off"}, map[string]string{v1alpha1.EnabledAnnotation: "false"})
	add("on", v1alpha1.DeviceSettings{Notice: "on"}, nil)
	for group, want := range map[string]string{"default/on": "on", "default/off": "default", "default/gone": "default"} {
		var cfg deviceproto.Config
		w.config(w.enrolled("a", devicev1.DeviceTokenSpec{Group: group})).want(200, "").into(&cfg)
		if cfg.Logging.Notice != want {
			t.Errorf("%s: notice %q, want %q", group, cfg.Logging.Notice, want)
		}
	}
}

// TestForwarded: a follower sends the command to the primary, with digests only, and
// answers with its result.
func TestForwarded(t *testing.T) {
	primary, follower := newWorld(t), newWorld(t)
	var sent []string
	follower.options.Forward = func(ctx context.Context, command AgentCommand) (AgentResult, bool, error) {
		data, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, string(data))
		var received AgentCommand
		if err := json.Unmarshal(data, &received); err != nil {
			t.Fatal(err)
		}
		var out AgentResult
		err = primary.Run(ctx, Command{}, func(ctx context.Context, tx Tx) error {
			var err error
			out, err = primary.service.RunAgent(ctx, tx, received)
			return err
		})
		data, _ = json.Marshal(out)
		out = AgentResult{}
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		for _, o := range primary.stored { // the pull
			follower.stored[store.KeyOf(o)] = o
		}
		return out, true, err
	}
	follower.serve()

	// The token has not arrived at the follower yet, and it is asked all the same.
	token := primary.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	m := newMachine("a")
	m.from = netip.MustParseAddr("2001:db8::7")
	follower.enroll(m, token).want(201, "")
	follower.config(m).want(200, "")
	if primary.audits[0].Request.IP != "2001:db8::7" {
		t.Errorf("event %+v", primary.audits[0])
	}
	follower.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	primary.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	r := follower.enroll(newMachine("b"), "").enrolled(201)
	for _, s := range sent {
		if strings.Contains(s, "kde_") || strings.Contains(s, "kdd_") || strings.Contains(s, strings.ReplaceAll(r.Activation.Code, "-", "")) {
			t.Errorf("a secret on the way to the primary: %s", s)
		}
	}
	if a := follower.call(request{method: "DELETE", path: "/device", auth: m.credential}); a.status != 204 {
		t.Errorf("leave: %d %s", a.status, a.body)
	}
	if follower.commits != 0 || primary.commits != 3 {
		t.Errorf("%d commits on the follower, %d on the primary", follower.commits, primary.commits)
	}

	follower.options.Forward = func(context.Context, AgentCommand) (AgentResult, bool, error) {
		return AgentResult{}, true, api.DeviceError(503, "completion_unknown", "x", "", 0)
	}
	follower.serve()
	follower.enroll(m, token).want(503, "completion_unknown")
}

// TestCommandFromAnotherNode: the primary trusts nothing of what a follower sends.
func TestCommandFromAnotherNode(t *testing.T) {
	w := newWorld(t)
	m := newMachine("a")
	good := func() AgentCommand {
		return AgentCommand{Enroll: &EnrollCommand{Token: &Proof{ID: specTokenID, SHA256: devicecred.Hash(specToken)}, Format: 1, Request: m.request("token")}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	code := deviceproto.ActivationDigest("AAAAAAAA")
	for name, change := range map[string]func(c *AgentCommand){
		"empty":              func(c *AgentCommand) { *c = AgentCommand{} },
		"two commands":       func(c *AgentCommand) { c.Leave = &LeaveCommand{Credential: *c.Enroll.Token} },
		"no proof":           func(c *AgentCommand) { c.Enroll.Token = nil },
		"token and code":     func(c *AgentCommand) { c.Enroll.CodeSHA256 = code },
		"malformed token":    func(c *AgentCommand) { c.Enroll.Token.SHA256 = specToken },
		"malformed ID":       func(c *AgentCommand) { c.Enroll.Token.ID = "x" },
		"browser with token": func(c *AgentCommand) { c.Enroll.Request.Activation = "browser" },
		"malformed code": func(c *AgentCommand) {
			*c.Enroll = EnrollCommand{CodeSHA256: "AAAAAAAA", Format: 1, Request: m.request("browser")}
		},
		"platform":  func(c *AgentCommand) { c.Enroll.Request.Device.Platform = "plan9" },
		"host name": func(c *AgentCommand) { c.Enroll.Request.Device.Hostname = "a\nb" },
		"rotate":    func(c *AgentCommand) { *c = AgentCommand{Rotate: &RotateCommand{}} },
		"leave":     func(c *AgentCommand) { *c = AgentCommand{Leave: &LeaveCommand{}} },
	} {
		c := good()
		change(&c)
		if err := w.Run(context.Background(), Command{}, func(ctx context.Context, tx Tx) error {
			_, err := w.service.RunAgent(ctx, tx, c)
			return err
		}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// A wrong digest and an unknown format are refusals, not errors.
	w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	c := good()
	c.Enroll.Format = 9
	for want, c := range map[deviceproto.ErrorKey]AgentCommand{
		"enrollment_token_invalid": good(), "format_unsupported": c,
		"device_unknown": {Leave: &LeaveCommand{Credential: Proof{ID: specID, SHA256: devicecred.Hash(specFirst)}}},
	} {
		var out AgentResult
		if err := w.Run(context.Background(), Command{}, func(ctx context.Context, tx Tx) (err error) {
			out, err = w.service.RunAgent(ctx, tx, c)
			return err
		}); err != nil || out.Error == nil || out.Error.Key != want {
			t.Errorf("got %+v, %v, want %s", out, err, want)
		}
	}
}

// TestMarksConnection: the devices listener closes a connection that has proved nothing.
func TestMarksConnection(t *testing.T) {
	w := newWorld(t)
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	m := newMachine("a")
	marked := func(auth, method, path string, body any) bool {
		t.Helper()
		ctx, conn := devicecred.NewConn(context.Background())
		h := w.handler
		w.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { h.ServeHTTP(rw, r.WithContext(ctx)) })
		defer func() { w.handler = h }()
		w.call(request{method: method, path: path, auth: auth, body: body})
		return conn.Marked()
	}
	if marked("", "GET", "/hello", nil) || marked(specFirst, "GET", "/config", nil) || marked(specToken, "GET", "/hello", nil) {
		t.Error("marked without a proof")
	}
	if !marked(token, "GET", "/hello", nil) || !marked(token, "POST", "/enroll", m.request("token")) || !marked(m.credential, "GET", "/config", nil) {
		t.Error("not marked with a proof")
	}
}
