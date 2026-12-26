package devices

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

func turnBrowserOn(c *config.Config) { c.Devices.Enrollment.Browser = true }

// TestStrangersReachTheStoreSeldom: a browser enrollment needs no secret, so a stranger
// with many addresses must not be able to keep the only writer of the store busy. Every
// start is a transaction, and the first of each source a commit.
func TestStrangersReachTheStoreSeldom(t *testing.T) {
	w := newWorld(t)
	w.configure(turnBrowserOn)
	token := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 0})
	const strangers = 1000
	limited := 0
	for i := range strangers {
		m := newMachine("x")
		m.id, m.from = fmt.Sprint(i), netip.MustParseAddr(fmt.Sprintf("2001:db8:%x::1", i))
		if w.enroll(m, "").status == http.StatusTooManyRequests {
			limited++
		}
	}
	if n := len(w.commands); n > browserStartsPerMinute || limited < strangers-browserStartsPerMinute {
		t.Errorf("%d commands and %d commits of %d strangers in one second, %d limited", n, w.committed(), strangers, limited)
	}
	// Whoever has a link does not notice.
	w.enroll(newMachine("mine"), token).want(201, "")
	// And when the enrollments that nobody confirmed have ended, everything is as before.
	w.wait(deviceproto.ActivationSeconds * time.Second)
	m := newMachine("late")
	m.from = netip.MustParseAddr("198.51.100.7")
	if a := w.enroll(m, ""); a.status != 201 {
		t.Errorf("afterwards: %d %s", a.status, a.body)
	}
}

// TestOpenPerSourceWhenRepeated: a repeated browser enrollment moves to the address it
// comes from, and must not gather more open ones there than that address may have.
func TestOpenPerSourceWhenRepeated(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.configure(turnBrowserOn)
		here := netip.MustParseAddr("192.0.2.1")
		var all []*machine
		for i := range 3 {
			for range deviceproto.OpenBrowserPerSource {
				m := newMachine("x")
				m.id, m.from = m.credential, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)})
				w.enroll(m, "").want(201, "")
				all = append(all, m)
			}
		}
		for i, m := range all {
			if i%deviceproto.OpenBrowserPerSource == 0 {
				w.wait(time.Minute)
			}
			m.from = here
			if a := w.enroll(m, ""); a.status != 200 && a.status != 429 {
				t.Fatalf("%d %s", a.status, a.body)
			}
		}
		open := 0
		for _, d := range w.devices() {
			if sourceOf(d) == source(here) && !d.Lapsed(w.clock()) {
				open++
			}
		}
		if open != deviceproto.OpenBrowserPerSource {
			t.Errorf("%d open enrollments of one source, want %d", open, deviceproto.OpenBrowserPerSource)
		}
		// One that is there already gets a new code.
		w.wait(time.Minute)
		w.enroll(all[0], "").want(200, "")
	})
}

// TestBrowserEnrollmentTurnedOff: an administrator who turns it off, perhaps because
// somebody sends codes around, does not have to wait until the open codes have expired.
func TestBrowserEnrollmentTurnedOff(t *testing.T) {
	ctx := context.Background()
	for name, off := range map[string]func(c *config.Config){
		"browser enrollment": func(c *config.Config) { c.Devices.Enrollment.Browser = false },
		"devices":            func(c *config.Config) { c.Devices.Enabled = false },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.configure(turnBrowserOn)
			w.configure(func(c *config.Config) { c.Devices.Enrollment.RequireApproval = false })
			m := newMachine("a")
			code := w.enroll(m, "").enrolled(201).Activation.Code
			w.configure(off)
			if _, err := w.service.LookupDeviceActivation(ctx, code, dana); err == nil {
				t.Error("the code can still be looked up")
			}
			_, err := w.service.ActivateDevice(ctx, code, dana)
			if d := w.device(m.deviceID()); err == nil || d.Spec.State != devicev1.StatePending {
				t.Errorf("the device is %s, %v", d.Spec.State, err)
			}
			if e := apiError(t, err, 409, "conflict"); e.Body.Hint == nil {
				t.Error("no hint")
			}
		})
	}
}

// TestDeletedMeanwhile: on Kubernetes another replica can delete a device between the
// reading and the deletion. The driver then says "not found", and that is a conflict:
// the command looks again and must not end with "the request failed".
func TestDeletedMeanwhile(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.kube = true
	m, n := w.enrolled("a", devicev1.DeviceTokenSpec{}), w.enrolled("b", devicev1.DeviceTokenSpec{})
	items := []api.DeviceBatchItem{w.item(m.deviceID()), w.item(n.deviceID())}
	gone := func(id string) {
		done := false
		w.broken = func(write string) error {
			if write == "delete Device/"+id && !done {
				done = true
				delete(w.stored, store.Key{Kind: kindDevice, Name: id})
				return store.ErrNotFound
			}
			return nil
		}
	}
	gone(m.deviceID())
	p, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: "revoke", Items: items}, admin)
	if err != nil || len(p.Processed.Success) != 1 || p.Processed.Success[0].Item != n.deviceID() || len(p.Processed.Errors) != 1 {
		t.Errorf("batch: %+v, %v", p, err)
	}
	m = w.enrolled("c", devicev1.DeviceTokenSpec{})
	gone(m.deviceID())
	refused(t, w.service.RevokeDevice(ctx, m.deviceID()), 404, "not_found")

	made, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{}, admin)
	if err != nil {
		t.Fatal(err)
	}
	first := true
	w.broken = func(write string) error {
		if write == "delete DeviceToken/"+made.ID && first {
			first = false
			delete(w.stored, store.Key{Kind: kindToken, Name: made.ID})
			return store.ErrNotFound
		}
		return nil
	}
	refused(t, w.service.DeleteDeviceToken(ctx, made.ID), 404, "not_found")
}

// TestProfileQuotes: PowerShell takes the typographic quotes for the straight one, so an
// address with one of them would end the string and run the rest as a command.
func TestProfileQuotes(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) {
		c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "web", DNS: "https://dns.home.example/a\u2019; calc; \u2018/dns-query", Trust: "webpki", Scope: "public", Addresses: []string{"203.0.113.5"}}}
	})
	p, err := w.service.CreateDeviceProfile(context.Background(), api.DeviceProfileRequest{DisplayName: "PC", Platform: "windows", Endpoint: "web"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(p.Instructions+p.Template, "\u2018\u2019\u201a\u201b") || strings.Contains(p.Template, " ") {
		t.Errorf("template %s\n%s", p.Template, p.Instructions)
	}
	label := p.Template[strings.LastIndexByte(p.Template, '/')+1:]
	if cred, _, ok := devicecred.FromLabel(label); !ok || cred.ID != p.Device.ID {
		t.Errorf("template %s", p.Template)
	}
}

// TestOwnDevicesHideOthers: whoever may only see his own devices learns nothing about
// the others, not even that an ID exists.
func TestOwnDevicesHideOthers(t *testing.T) {
	w := newWorld(t)
	file := w.fromFile("ffffffffffff", "from-a-file")
	refused(t, w.service.RemoveOwnDevice(context.Background(), file.Name, dana), 404, "not_found")
}

// TestStrangersLeaveNoStatus: the registry is for devices that somebody has confirmed.
// Anybody can start a browser enrollment, and the registry keeps an entry for a day.
func TestStrangersLeaveNoStatus(t *testing.T) {
	w := newWorld(t)
	w.configure(turnBrowserOn)
	m := newMachine("a")
	w.enroll(m, "").want(201, "")
	w.config(m).want(403, "device_unconfirmed")
	if e := w.status.Snapshot(); len(e) != 0 {
		t.Errorf("registry %+v", e)
	}
	code := w.enroll(m, "").enrolled(200).Activation.Code
	if _, err := w.service.ActivateDevice(context.Background(), code, dana); err != nil {
		t.Fatal(err)
	}
	w.config(m).want(403, "device_pending")
	if e := w.status.Snapshot(); len(e) != 1 {
		t.Errorf("registry %+v", e)
	}
}

// TestActivationWithoutSeat: a person who only confirms his own laptop is no
// administrator of the license and gets no number.
func TestActivationWithoutSeat(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.configure(turnBrowserOn)
	w.configure(func(c *config.Config) { c.Devices.Enrollment.RequireApproval = false })
	w.enrolled("a", devicev1.DeviceTokenSpec{})
	w.seats = 1
	code := w.code(newMachine("b"), "BBBBBBBB")
	_, err := w.service.ActivateDevice(ctx, code, dana)
	if e := apiError(t, err, 402, "license_required"); strings.ContainsAny(e.Body.Message, "0123456789") {
		t.Errorf("message %q", e.Body.Message)
	}
	if !strings.Contains(w.log.String(), "allows 1") {
		t.Errorf("the log does not name the numbers: %s", w.log.String())
	}
	_, err = w.service.ActivateDevice(ctx, code, admin)
	if e := apiError(t, err, 402, "license_required"); !strings.Contains(e.Body.Message, "allows 1") {
		t.Errorf("message %q", e.Body.Message)
	}
}

// TestInstanceNotReady: Options.Instance says that an error means "not ready".
func TestInstanceNotReady(t *testing.T) {
	ready := true
	w := newWorld(t, func(o *Options) {
		o.Instance = func(context.Context) (string, error) {
			if !ready {
				return "", errors.New("the store has no cluster ID yet")
			}
			return specInstance, nil
		}
	})
	m, token := w.enrolled("a", devicev1.DeviceTokenSpec{}), w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	ready = false
	w.call(request{method: "GET", path: "/hello", auth: m.credential}).want(503, "unavailable")
	w.config(m).want(503, "unavailable")
	w.enroll(newMachine("b"), token).want(503, "unavailable")
	_, err := w.service.DeviceSetup(context.Background(), "")
	refused(t, err, 503, "unavailable")
	_, err = w.service.CreateDeviceToken(context.Background(), api.DeviceTokenRequest{}, admin)
	refused(t, err, 503, "unavailable")
}

// TestCheckEndsDuringVerification: net/http verifies a certificate in a goroutine that
// goes on when the time of the request is up, while the check already sorts the error.
// For the race detector; it does not see the two through the transport.
func TestCheckEndsDuringVerification(t *testing.T) {
	w := newWorld(t)
	for range 100 {
		p := endpointCheck{s: w.service}.proof(deviceproto.Endpoint{Trust: deviceproto.TrustPin}, "https://192.0.2.1/dns-query")
		done := make(chan error)
		go func() { done <- p.config().VerifyConnection(tls.ConnectionState{}) }()
		if result, _ := p.failure(context.DeadlineExceeded); result != api.DeviceCheckUnreachable && result != api.DeviceCheckBadCertificate {
			t.Errorf("result %s", result)
		}
		if <-done == nil {
			t.Error("no certificate was accepted")
		}
		if result, hint := p.failure(context.DeadlineExceeded); result != api.DeviceCheckBadCertificate || hint != hintStranger {
			t.Errorf("afterwards %s, %s", result, hint)
		}
	}
}

// TestApprovalKeepsTheNewerRecord: a laptop that was enrolled twice uses the credential
// of the later enrollment. Approving the earlier one, alone or with "select all", must
// not remove the record that the laptop needs.
func TestApprovalKeepsTheNewerRecord(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		spec := devicev1.DeviceTokenSpec{MaxUses: 0, RequireApproval: true, ReplaceSameMachine: true}
		first := w.enrolled("laptop", spec)
		w.wait(time.Hour)
		second := w.enrolled("laptop", spec)
		w.wait(time.Hour)
		p, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: "approve", Items: []api.DeviceBatchItem{w.item(first.deviceID()), w.item(second.deviceID())}}, admin)
		if err != nil || len(p.Processed.Errors) != 0 {
			t.Fatalf("%+v, %v", p, err)
		}
		if all := w.devices(); len(all) != 1 || all[0].Name != second.deviceID() || all[0].Spec.State != devicev1.StateActive {
			t.Errorf("left are %+v", all)
		}
		w.config(second).want(200, "")

		// The same with a device that is active already.
		old := w.enrolled("other", spec)
		w.wait(time.Hour)
		now := w.enrolled("other", devicev1.DeviceTokenSpec{})
		if _, err := w.service.ApproveDevice(ctx, old.deviceID(), api.DeviceApproval{UID: string(w.device(old.deviceID()).UID)}, admin); err != nil {
			t.Fatal(err)
		}
		w.config(now).want(200, "")
	})
}

// onSQLite is a world on the real store of a server.
func onSQLite(t *testing.T, change ...func(*Options)) *world {
	return newWorld(t, append(change, func(o *Options) {
		db := openStore(t, o.Now)
		o.Runner, o.Reader, o.License = db, db, anyTxLicense{o.License.(fakeLicense)}
	})...)
}

// storedDevices reads the devices through the service, whatever the store is.
func (w *world) storedDevices() []*devicev1.Device {
	w.t.Helper()
	list, err := readDevices(context.Background(), w.service.opts.Reader)
	if err != nil {
		w.t.Fatal(err)
	}
	return list
}

// made is an enrollment token from the API.
func (w *world) made(r api.DeviceTokenRequest) *api.DeviceTokenCreated {
	w.t.Helper()
	out, err := w.service.CreateDeviceToken(context.Background(), r, admin)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// TestRacesOnSQLite are the races for the last seats and for a link that works once, in
// the real store: at the same moment, from different addresses.
func TestRacesOnSQLite(t *testing.T) {
	race := func(w *world, secret string) map[string]int {
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := map[string]int{}
		for i := range byte(20) {
			wg.Go(func() {
				m := newMachine("laptop")
				m.id, m.from = fmt.Sprint(i), netip.AddrFrom4([4]byte{192, 0, 2, i})
				a := w.enroll(m, secret)
				mu.Lock()
				defer mu.Unlock()
				got[fmt.Sprint(a.status, " ", a.key())]++
			})
		}
		wg.Wait()
		return got
	}
	t.Run("seats", func(t *testing.T) {
		w := onSQLite(t)
		w.seats = 5
		got := race(w, w.made(api.DeviceTokenRequest{MaxUses: ptr(0)}).Secret)
		names := map[string]bool{}
		for _, d := range w.storedDevices() {
			names[d.Spec.Name] = true
		}
		if got["201 "] != 5 || got["402 license_required"] != 15 || len(names) != 5 || len(w.storedDevices()) != 5 {
			t.Errorf("%v, names %v", got, names)
		}
	})
	t.Run("one use", func(t *testing.T) {
		w := onSQLite(t)
		got := race(w, w.made(api.DeviceTokenRequest{}).Secret)
		if got["201 "] != 1 || got["401 enrollment_token_used"] != 19 || len(w.storedDevices()) != 1 {
			t.Errorf("%v", got)
		}
	})
	t.Run("one credential", func(t *testing.T) {
		// The agent repeats the same request while the first is still running.
		w := onSQLite(t)
		secret, m := w.made(api.DeviceTokenRequest{}).Secret, newMachine("laptop")
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if a := w.enroll(m, secret); a.status != 201 && a.status != 200 {
					t.Errorf("%d %s", a.status, a.body)
				}
			})
		}
		wg.Wait()
		if n := len(w.storedDevices()); n != 1 {
			t.Errorf("%d devices", n)
		}
	})
	t.Run("approvals", func(t *testing.T) {
		w := onSQLite(t)
		w.seats = 1
		secret := w.made(api.DeviceTokenRequest{MaxUses: ptr(0), RequireApproval: ptr(true)}).Secret
		for i := range 6 {
			m := newMachine("laptop")
			m.id = fmt.Sprint(i)
			w.enroll(m, secret).want(201, "")
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		done := 0
		for _, d := range w.storedDevices() {
			wg.Go(func() {
				_, err := w.service.ApproveDevice(context.Background(), d.Name, api.DeviceApproval{UID: string(d.UID)}, admin)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					done++
				}
			})
		}
		wg.Wait()
		if done != 1 {
			t.Errorf("%d approvals for one seat", done)
		}
	})
}

// TestLifeOfRecordsOnSQLite: the commands that write several objects, in the real store.
func TestLifeOfRecordsOnSQLite(t *testing.T) {
	ctx := context.Background()
	w := onSQLite(t)
	w.configure(turnBrowserOn)
	for name, r := range map[string]api.DeviceTokenRequest{"one use": {}, "many uses": {MaxUses: ptr(3)}} {
		secret, m := w.made(r).Secret, newMachine("laptop")
		w.enroll(m, secret).want(201, "")
		if err := w.service.RevokeDevice(ctx, m.deviceID()); err != nil {
			t.Fatal(err)
		}
		w.config(m).want(401, "device_unknown")
		// The laptop still has the link and its credential.
		if a := w.enroll(m, secret); name == "one use" && a.status != 401 {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}

	// A lapsed browser enrollment gives up its ID and its name in the transaction that
	// needs them.
	m := newMachine("browser")
	w.enroll(m, "").want(201, "")
	w.wait(deviceproto.ActivationSeconds * time.Second)
	w.enroll(m, "").want(201, "")

	// The janitor makes tokens forget a device and removes both in one transaction.
	secret, m := w.made(api.DeviceTokenRequest{ExpiresIn: ptr("1h"), RequireApproval: ptr(true)}).Secret, newMachine("old")
	w.enroll(m, secret).want(201, "")
	w.wait(keepExpiredTokens + 2*time.Hour)
	if err := w.service.Janitor(ctx); err != nil {
		t.Fatal(err)
	}
	tokens, err := readTokens(ctx, w.service.opts.Reader)
	if err != nil || len(tokens) != 0 {
		t.Errorf("tokens %+v, %v", tokens, err)
	}
	for _, d := range w.storedDevices() {
		if d.Lapsed(w.clock()) {
			t.Errorf("%s is still there", d.Name)
		}
	}
	w.config(m).want(403, "device_pending")
}

// TestMachineIsAClaim: whoever says that he is another laptop gets nothing of it, unless
// an administrator made the link for that.
func TestMachineIsAClaim(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.configure(turnBrowserOn)
		victim := w.enrolled("laptop", devicev1.DeviceTokenSpec{Owner: "dana", Group: w.group("field", nil)})
		thief := func() *machine {
			m := newMachine("laptop")
			m.id = victim.id
			return m
		}
		m := thief()
		reply := w.enroll(m, w.addToken(devicev1.DeviceTokenSpec{})).enrolled(201)
		if reply.Device.ID == victim.deviceID() || reply.Device.Name == "laptop" {
			t.Errorf("%+v", reply.Device)
		}
		if d := w.device(m.deviceID()); d.Spec.Owner != "" || d.Spec.Group == "default/field" {
			t.Errorf("%+v", d.Spec)
		}
		// Without a secret nobody replaces anything, also not when it is confirmed.
		w.code(thief(), "CCCCCCCC")
		if _, err := w.service.ActivateDevice(context.Background(), "CCCC-CCCC", admin); err != nil {
			t.Fatal(err)
		}
		w.config(victim).want(200, "")
		// The ID of the victim with another secret, with a token and without.
		m = thief()
		m.credential = "kdd_" + victim.deviceID() + "_" + strings.Repeat("A", 43)
		w.enroll(m, w.addToken(devicev1.DeviceTokenSpec{ReplaceSameMachine: true})).want(409, "credential_conflict")
		w.enroll(m, "").want(409, "credential_conflict")
		w.config(m).want(401, "device_unknown")
		w.config(victim).want(200, "")
	})
}

// TestHostileProfile: the values of a profile come from people and from the settings.
func TestHostileProfile(t *testing.T) {
	const evil = `</string><key>ProhibitDisablement</key><true/><string>&"'<!--]]>`
	w := newWorld(t)
	w.configure(func(c *config.Config) {
		c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "web", DNS: "https://dns.home.example/" + strings.ReplaceAll(evil, "/", ""), Trust: "webpki", Scope: "public", Addresses: []string{"203.0.113.5"}}}
	})
	p, err := w.service.CreateDeviceProfile(context.Background(), api.DeviceProfileRequest{DisplayName: evil, Owner: evil, Platform: "apple", Endpoint: "web"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(p.ContentBase64)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "ProhibitDisablement</key>") || strings.Contains(string(data), "<!--") {
		t.Errorf("%s", data)
	}
	if _, err := parsePlist(data); err != nil {
		t.Errorf("%v\n%s", err, data)
	}
	if strings.ContainsAny(p.Filename, "/\\\"<> ") {
		t.Errorf("file name %q", p.Filename)
	}
}

// TestScanDoesNotFillTheLog: requests that present nothing leave no line, also while the
// settings cannot be read.
func TestScanDoesNotFillTheLog(t *testing.T) {
	broken := true
	w := newWorld(t, func(o *Options) {
		have := o.Settings
		o.Settings = func(ctx context.Context) (*config.Config, error) {
			if broken {
				return nil, errors.New("no settings")
			}
			return have(ctx)
		}
	})
	for range 20 {
		w.call(request{method: "GET", path: "/hello"}).want(404, "")
	}
	if n := strings.Count(w.log.String(), "\n"); n != 0 {
		t.Errorf("%d lines: %s", n, w.log.String())
	}
	w.call(request{method: "GET", path: "/hello", auth: specFirst}).want(503, "unavailable")
	if !strings.Contains(w.log.String(), "no settings") {
		t.Error("the cause is not in the log")
	}
}

// TestOwnActivationRows are the rows of 10.3 that a person uses, and removing a device
// over the node limit.
func TestOwnActivationRows(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		seats    int
		nodes    error
		approval bool
		status   int
	}{
		"a free seat":              {5, nil, false, 0},
		"no free seat":             {1, nil, false, 402},
		"no free seat, approval":   {1, nil, true, 0},
		"no license":               {0, nil, false, 402},
		"no license, approval":     {0, nil, true, 402},
		"over the nodes":           {5, license.ErrNodeLimit, false, 402},
		"over the nodes, approval": {5, license.ErrNodeLimit, true, 402},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.configure(turnBrowserOn)
			w.configure(func(c *config.Config) { c.Devices.Enrollment.RequireApproval = tc.approval })
			mine := w.enrolled("a", devicev1.DeviceTokenSpec{Owner: "dana"})
			w.code(newMachine("b"), "BBBBBBBB")
			w.seats, w.nodes = tc.seats, tc.nodes
			_, err := w.service.ActivateDevice(ctx, "BBBBBBBB", dana)
			if tc.status == 0 {
				if err != nil {
					t.Error(err)
				}
			} else {
				refused(t, err, tc.status, "license_required")
			}
			w.config(mine).want(200, "")
			if err := w.service.RemoveOwnDevice(ctx, mine.deviceID(), dana); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestLinkIsNoWayAroundTheAdministrator: a link for an existing device renews its
// credential and nothing else, and a repeated enrollment tells a disabled laptop nothing
// that GET /config would refuse.
func TestLinkIsNoWayAroundTheAdministrator(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		waiting := w.enrolled("waiting", devicev1.DeviceTokenSpec{RequireApproval: true})
		again := newMachine("waiting")
		reply := w.enroll(again, w.made(api.DeviceTokenRequest{Device: waiting.deviceID()}).Secret).enrolled(200)
		if reply.Device.State != deviceproto.StatePending || reply.Config != nil || w.device(waiting.deviceID()).Spec.State != devicev1.StatePending {
			t.Errorf("%+v", reply)
		}
		w.config(again).want(403, "device_pending")
		w.config(waiting).want(401, "device_unknown")

		token, m := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 3}), newMachine("thief")
		w.enroll(m, token).want(201, "")
		link := w.made(api.DeviceTokenRequest{Device: m.deviceID()}).Secret
		if _, err := w.edit(m.deviceID(), api.DeviceUpdate{State: ptr("disabled")}); err != nil {
			t.Fatal(err)
		}
		w.enroll(m, token).want(403, "device_disabled")
		w.enroll(newMachine("thief"), link).want(403, "device_disabled")
		if d := w.device(m.deviceID()); d.Spec.State != devicev1.StateDisabled || len(d.Spec.Credentials) != 1 {
			t.Errorf("%+v", d.Spec)
		}
	})
}
