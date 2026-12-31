package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/auth/keys"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// serveLog collects what a node started from now on logs. The logger of runServe takes
// the standard output when it starts.
func serveLog(t *testing.T) (read func() []byte, restore func()) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "serve.log"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = f
	restore = sync.OnceFunc(func() { os.Stdout = old })
	t.Cleanup(func() { restore(); _ = f.Close() })
	return func() []byte {
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return data
	}, restore
}

// TestRunServeDevicesStandalone is the life of a device on one node with the SQLite store.
func TestRunServeDevicesStandalone(t *testing.T) {
	logged, restore := serveLog(t)
	cfg := devicesConfig(t)
	cfg.Log.Level = "debug"
	cfg.Querylog.Enabled, cfg.Querylog.Privacy = true, "full"
	cfg.Querylog.Exclude.SUDN = false // the zone of this test is in .test
	startLicensedMount(t, cfg, deviceSeatsKey(t, 5))
	restore()
	n := &devicesNode{cfg: cfg, deviceAdmin: newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)}
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)

	// Off, as on every new node.
	if setup := n.awaitListener(api.DeviceListenerOff); setup.Enabled || setup.InstanceSaved || !setup.Enrollment.Allowed || setup.Enrollment.Limit != 5 {
		t.Fatalf("%+v", setup)
	}
	n.want(http.MethodPost, "/devices/tokens", map[string]any{}, http.StatusConflict, api.KeyConflict)
	if _, err := net.DialTimeout("tcp", cfg.Listeners.Devices.Address, time.Second); err == nil {
		t.Fatal("something listens for devices")
	}

	n.setup = n.turnOn(cfg.Listeners.Devices.Address, nil)
	made := n.token(map[string]any{"owner": "bob"})
	l := newLaptop(t, made.Link, "bobs-laptop")
	first := l.enrollOnce()
	if first.status != http.StatusCreated {
		t.Fatal(first.status, string(first.body))
	}
	l.enrolled(first)
	tag := l.resolves().tag // at once, with the new credential

	// The reply was lost: the same request gives the same device.
	again := l.enrollOnce()
	if again.status != http.StatusOK {
		t.Fatal(again.status, string(again.body))
	}
	id := l.device.ID
	if l.enrolled(again); l.device.ID != id {
		t.Fatal("a second device")
	}
	list := n.devices()
	if len(list.Items) != 1 || list.Enrollment.InUse != 1 || list.Items[0].Owner != "bob" || list.Items[0].EnrolledVia != "token:"+made.ID {
		t.Fatalf("%+v", list)
	}
	// The link is used up for everybody else.
	if other := newLaptop(t, made.Link, "eves-laptop").enrollOnce(); other.status != http.StatusUnauthorized || other.key() != string(deviceproto.ErrKeyTokenUsed) {
		t.Fatal(other.status, string(other.body))
	}

	cfgNow, _ := l.getConfig()
	if cfgNow.Tag != tag || cfgNow.Instance != n.setup.Instance || cfgNow.Device.Name != "bobs-laptop" {
		t.Fatalf("tag of the DNS answer %s, config %+v", tag, cfgNow)
	}
	// A change of the group reaches the device with its next query.
	n.await(http.MethodPost, "/objects/clientgroups", map[string]any{"apiVersion": "kudurru.io/v1alpha1", "kind": "ClientGroup",
		"metadata": map[string]any{"name": "laptops", "namespace": "default"}, "spec": map[string]any{"devices": map[string]any{"failMode": "closed"}}}, http.StatusCreated, nil)
	d := n.device(id)
	n.await(http.MethodPatch, "/devices/"+id, map[string]any{"uid": d.UID, "resourceVersion": d.ResourceVersion, "group": "default/laptops"}, http.StatusOK, nil)
	n.want(http.MethodPatch, "/devices/"+id, map[string]any{"uid": d.UID, "resourceVersion": d.ResourceVersion, "name": "other"}, http.StatusConflict, api.KeyConflict)
	if now := l.resolves().tag; now == tag {
		t.Fatal("the answer still has the tag of the old config")
	} else if got, _ := l.getConfig(); got.Tag != now || got.Policy.FailMode != deviceproto.FailClosed {
		t.Fatalf("%s %+v", now, got)
	}

	// Status and the view of the fleet.
	if got := l.sendStatus(); got.status != http.StatusNoContent {
		t.Fatal(got.status, string(got.body))
	}
	d = n.device(id)
	if d.Status == nil || d.Status.Protection != string(deviceproto.ProtectionProtected) || d.Status.Node != cfg.Node.Name || d.Status.Transport != "doh" || !strings.HasPrefix(d.Status.Address, "127.") {
		t.Fatalf("%+v", d.Status)
	}
	if got := l.call(http.MethodPost, deviceproto.PathRotate, l.wire, deviceproto.RotateRequest{Credential: newLaptop(t, made.Link, "").request().Credential}); got.status != http.StatusConflict || got.key() != string(deviceproto.ErrKeyRotationNotDue) {
		t.Fatal(got.status, string(got.body))
	}

	// The query of an administrator as this device, and what the query log calls it.
	var asked struct {
		Rcode  string `json:"rcode"`
		Status string `json:"status"`
	}
	n.await(http.MethodPost, "/dns/query", map[string]any{"name": devicesName, "device": id}, http.StatusOK, &asked)
	if asked.Rcode != "NOERROR" {
		t.Fatalf("%+v", asked)
	}
	eventually(t, 20*time.Second, "the query log", func() bool {
		got := n.do(http.MethodGet, "/queries?limit=50", nil)
		return got.status == http.StatusOK && bytes.Contains(got.body, []byte("bobs-laptop"))
	})

	// Disabled and enabled again. The limit is one query for the refusal to arrive.
	state := func(to string) {
		t.Helper()
		d := n.device(id)
		n.await(http.MethodPatch, "/devices/"+id, map[string]any{"uid": d.UID, "resourceVersion": d.ResourceVersion, "state": to}, http.StatusOK, nil)
	}
	state("disabled")
	l.refused(deviceproto.RefusalDisabled)
	if _, got := l.getConfig(); got.status != http.StatusForbidden || got.key() != string(deviceproto.ErrKeyDeviceDisabled) {
		t.Fatal(got.status, string(got.body))
	}
	state("active")
	l.resolves()

	// A second laptop leaves by itself, and the first one is stolen.
	second := n.laptop("annas-laptop").enroll()
	second.resolves()
	second.leave()
	second.refused(deviceproto.RefusalUnknown)
	n.await(http.MethodDelete, "/devices/"+id, nil, http.StatusNoContent, nil)
	l.refused(deviceproto.RefusalUnknown)
	if list := n.devices(); len(list.Items) != 0 || list.Enrollment.InUse != 0 {
		t.Fatalf("%+v", list)
	}

	// Off and on again without a restart.
	third := n.laptop("carols-laptop").enroll()
	n.await(http.MethodPatch, "/settings", map[string]any{"devices": map[string]any{"enabled": false}}, http.StatusOK, nil)
	n.awaitListener(api.DeviceListenerOff)
	third.transport.CloseIdleConnections()
	if got, err := third.ask(devicesName); err == nil {
		t.Fatal("the listener still answers", got)
	}
	n.await(http.MethodPatch, "/settings", map[string]any{"devices": map[string]any{"enabled": true}}, http.StatusOK, nil)
	n.awaitListener(api.DeviceListenerListening)
	third.resolves()

	checkDeviceAudit(t, n.deviceAdmin, "device.enroll", "devicetoken.create", "device.update", "device.leave", "device.revoke")
	metrics := deviceDo(t, http.DefaultClient, http.MethodGet, "http://"+cfg.Listeners.Metrics.Address+"/metrics", nil, nil)
	for _, want := range []string{`kudurru_devices{state="active"} 1`, `kudurru_devices{state="disabled"} 0`, `kudurru_devices_listener_up 1`} {
		if !bytes.Contains(metrics.body, []byte(want)) {
			t.Errorf("the metrics have no %s", want)
		}
	}

	secrets := map[string]string{"token": made.Secret, "bundle": made.Bundle, "credential": l.wire, "second credential": second.wire, "third credential": third.wire}
	audit := n.do(http.MethodGet, "/audit?limit=1000", nil)
	noDeviceSecret(t, "the audit log", audit.body, secrets)
	noDeviceSecret(t, "the metrics", metrics.body, secrets)
	noDeviceSecret(t, "the query log", n.do(http.MethodGet, "/queries?limit=500", nil).body, secrets)
	noDeviceSecret(t, "the list of devices", n.do(http.MethodGet, "/devices", nil).body, secrets)
	noDeviceSecret(t, "the list of links", n.do(http.MethodGet, "/devices/tokens", nil).body, secrets)
	log := logged()
	if !bytes.Contains(log, []byte("devices listener started")) || !bytes.Contains(log, []byte(`"level":"DEBUG"`)) {
		t.Fatal("this is not the log of the node")
	}
	noDeviceSecret(t, "the log", log, secrets)
	files := 0
	err := filepath.WalkDir(cfg.Node.DataDir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: the data directory of this test
		if err != nil {
			return err
		}
		files++
		noDeviceSecret(t, e.Name(), data, secrets)
		return nil
	})
	if err != nil || files < 3 {
		t.Fatal(err, files, "files in the data directory")
	}
}

// noDeviceSecret looks for each secret as it is and in the forms that a store or a log
// could give it.
func noDeviceSecret(t *testing.T, where string, data []byte, secrets map[string]string) {
	t.Helper()
	for name, s := range secrets {
		secret := s
		if i := strings.LastIndexByte(s[:min(len(s), 17)], '_'); i > 0 {
			secret = s[i+1:] // without the ID, which is no secret
		}
		for _, form := range [][]byte{[]byte(secret), []byte(base64.StdEncoding.EncodeToString([]byte(s)))} {
			if bytes.Contains(data, form) {
				t.Errorf("%s contains the %s", where, name)
			}
		}
	}
}

func checkDeviceAudit(t *testing.T, n *deviceAdmin, actions ...string) {
	t.Helper()
	got := n.do(http.MethodGet, "/audit?limit=1000", nil)
	if got.status != http.StatusOK {
		t.Fatal(got.status, string(got.body))
	}
	for _, action := range actions {
		if !bytes.Contains(got.body, []byte(`"`+action+`"`)) {
			t.Errorf("no audit event %s", action)
		}
	}
}

// lostReply sends the requests of a laptop and throws the answers away.
type lostReply struct {
	next http.RoundTripper
	on   atomic.Bool
}

var errLostReply = errors.New("the reply was lost")

func (l *lostReply) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := l.next.RoundTrip(r)
	if err != nil || !l.on.Load() {
		return res, err
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return nil, errLostReply
}

// TestRunServeDevicesLostReply repeats an enrollment whose answer did not arrive, and one
// that was cut off while the server worked on it.
func TestRunServeDevicesLostReply(t *testing.T) {
	n := startDevicesNode(t, 5, nil)
	l := n.laptop("bobs-laptop")
	lost := &lostReply{next: l.transport}
	lost.on.Store(true)
	l.http.Transport = lost
	if _, err := deviceTry(t.Context(), l.http, http.MethodPost, l.api+deviceproto.PathEnroll, l.request(), l.headers(l.secret)); !errors.Is(err, errLostReply) {
		t.Fatal(err)
	}
	lost.on.Store(false)
	got := l.enrollOnce()
	if got.status != http.StatusOK {
		t.Fatal(got.status, string(got.body))
	}
	l.enrolled(got)
	l.resolves()

	cut := n.laptop("annas-laptop")
	for i := range 12 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i*i)*time.Millisecond)
		_, _ = deviceTry(ctx, cut.http, http.MethodPost, cut.api+deviceproto.PathEnroll, cut.request(), cut.headers(cut.secret))
		cancel()
	}
	cut.enroll().resolves()
	if list := n.devices(); len(list.Items) != 2 || list.Enrollment.InUse != 2 {
		t.Fatalf("%+v", list.Items)
	}
}

// TestRunServeDevicesGiveWay: machines that enroll one after another leave an administrator
// the time to change something. His request belongs to one publication, and an enrollment
// that is committed before it has ended refuses it. An administrator who never comes to an
// end holds nobody up for long.
func TestRunServeDevicesGiveWay(t *testing.T) {
	n := startDevicesNode(t, 10, nil)
	link := n.token(map[string]any{"maxUses": 0}).Link
	enroll := func(machine string) <-chan deviceAnswer {
		l, out := newLaptop(t, link, machine), make(chan deviceAnswer, 1)
		go func() {
			got, err := deviceTry(t.Context(), l.http, http.MethodPost, l.api+deviceproto.PathEnroll, l.request(), l.headers(l.secret))
			if err != nil {
				t.Error(err)
			}
			out <- got
		}()
		return out
	}
	// change sends a change of the settings whose body begins with what during does. The
	// client sends it when the server reads it, and that is after the capture.
	change := func(qps int, during func()) deviceAnswer {
		t.Helper()
		body, err := json.Marshal(map[string]any{"devices": map[string]any{"rateLimit": map[string]any{"qps": qps}}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, n.base+"/settings", &bodyAfter{during: during, body: bytes.NewReader(body)})
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Kudurru-CSRF", n.csrf)
		r.Header.Set("Expect", "100-continue")
		transport := &http.Transport{ExpectContinueTimeout: time.Minute}
		defer transport.CloseIdleConnections()
		res, err := (&http.Client{Jar: n.client.Jar, Transport: transport}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return deviceAnswer{status: res.StatusCode, header: res.Header, body: data}
	}
	// next lets the group of commits that the last enrollment began come to its end, so
	// that the next enrollment begins another one.
	next := func() {
		n.await(http.MethodGet, "/devices", nil, http.StatusOK, nil)
		time.Sleep(deviceGroupWindow)
	}

	// A new zone takes some commits of the node itself until it is active, and they refuse a
	// change as well. A change that may take 3 seconds shows that they have come to an end.
	eventually(t, time.Minute, "the end of the start", func() bool {
		return change(300, func() { time.Sleep(3 * time.Second) }).status == http.StatusOK
	})
	if got := <-enroll("laptop-1"); got.status != http.StatusCreated {
		t.Fatalf("%d %s", got.status, got.body)
	}
	next()
	var second <-chan deviceAnswer
	got := change(301, func() {
		second = enroll("laptop-2")
		time.Sleep(300 * time.Millisecond) // the checks of a change on a large server
	})
	if got.status != http.StatusOK {
		t.Fatalf("an enrollment took the turn of the administrator: %d %s", got.status, got.body)
	}
	if got := <-second; got.status != http.StatusCreated {
		t.Fatalf("%d %s", got.status, got.body)
	}

	next()
	var enrolled deviceAnswer
	var took time.Duration
	got = change(302, func() {
		start := time.Now()
		enrolled = <-enroll("laptop-3")
		took = time.Since(start)
	})
	if enrolled.status != http.StatusCreated || took > 10*time.Second {
		t.Fatalf("a request without an end stopped the enrollments for %v: %d %s", took, enrolled.status, enrolled.body)
	}
	if got.status != http.StatusServiceUnavailable {
		t.Fatalf("a change of a publication that is no longer the last: %d %s", got.status, got.body)
	}
}

// bodyAfter is a request body that begins when during has returned.
type bodyAfter struct {
	during func()
	body   io.Reader
}

func (b *bodyAfter) Read(p []byte) (int, error) {
	if b.during != nil {
		b.during()
		b.during = nil
	}
	return b.body.Read(p)
}

// TestDeviceLimitUnderConcurrentEnrolls enrolls 20 laptops at the same time with a license
// of 5.
func TestDeviceLimitUnderConcurrentEnrolls(t *testing.T) {
	n := startDevicesNode(t, 5, nil)
	link := n.token(map[string]any{"maxUses": 0}).Link
	laptops := make([]*testLaptop, 20)
	answers := make([]deviceAnswer, len(laptops))
	for i := range laptops {
		laptops[i] = newLaptop(t, link, fmt.Sprintf("laptop-%d", i))
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, l := range laptops {
		wg.Go(func() {
			<-start
			for {
				got, err := deviceTry(t.Context(), l.http, http.MethodPost, l.api+deviceproto.PathEnroll, l.request(), l.headers(l.secret))
				if err != nil {
					t.Error(err)
					return
				}
				if answers[i] = got; got.status != http.StatusServiceUnavailable {
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	enrolled := 0
	for i, got := range answers {
		switch got.status {
		case http.StatusCreated, http.StatusOK:
			enrolled++
			laptops[i].enrolled(got)
			laptops[i].resolves()
		case http.StatusPaymentRequired:
			// The person at the laptop learns neither the number nor who the licensee is.
			if deviceproto.DecodeError(got.body).Message != deviceproto.LicenseMessage || strings.Contains(string(got.body), "5") {
				t.Errorf("%s", got.body)
			}
		default:
			t.Errorf("%d %s", got.status, got.body)
		}
	}
	list := n.devices()
	if enrolled != 5 || len(list.Items) != 5 || list.Enrollment.InUse != 5 || list.Enrollment.Reason != api.DeviceSeatsLimitReached || !list.Enrollment.Allowed {
		t.Fatalf("%d laptops enrolled, %d devices, %+v", enrolled, len(list.Items), list.Enrollment)
	}
}

// TestDeviceLicenseMatrix holds dev-docs/device-agent.md 10.3: what each state of the
// license allows. Everything that is not a new device works in every state.
func TestDeviceLicenseMatrix(t *testing.T) {
	var shift atomic.Int64 // of the clock of the license
	sign := trustTestKeyAt(t, func() time.Time { return time.Now().Add(time.Duration(shift.Load())) })
	key := func(devices int) string {
		return sign(license.Claims{Plan: license.PlanEnterprise, Nodes: 3, Devices: devices, Features: []license.Feature{license.FeatureDevices, license.FeatureAudit}})
	}
	cfg := devicesConfig(t)
	stop := startLicensedMount(t, cfg, "")
	n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	install := func(k string) {
		t.Helper()
		n.await(http.MethodPut, "/license", map[string]any{"key": k}, http.StatusOK, nil)
	}
	install(key(100))
	n.turnOn(cfg.Listeners.Devices.Address, map[string]any{"enrollment": map[string]any{"browser": true, "dashboardURL": "https://dns.example"}})

	type fixture struct {
		plain, approval, unused api.DeviceTokenCreated
		again                   string // a link for the keeper
		keeper, leaver, victim  *testLaptop
		pending                 *testLaptop
		code                    string // of a browser enrollment that waits
	}
	// settled repeats a request of a machine while the node publishes a change; an agent
	// does the same.
	settled := func(ask func() deviceAnswer) deviceAnswer {
		t.Helper()
		got := ask()
		for end := time.Now().Add(20 * time.Second); got.status == http.StatusServiceUnavailable && time.Now().Before(end); got = ask() {
			time.Sleep(20 * time.Millisecond)
		}
		return got
	}
	browser := func(machine string) (*testLaptop, deviceAnswer) {
		t.Helper()
		l := newLaptop(t, n.token(map[string]any{}).Link, machine)
		return l, settled(l.browser)
	}
	const (
		valid    = "valid"
		full     = "more devices than licensed"
		noNumber = "no number"
		lapsed   = "lapsed"
		removed  = "removed"
	)
	states := []string{valid, full, noNumber, lapsed, removed}
	fixtures := map[string]*fixture{}
	links := map[string]string{} // for a browser start, whose link needs a license to make
	for i, state := range states {
		f := &fixture{
			plain:    n.token(map[string]any{"maxUses": 0}),
			approval: n.token(map[string]any{"maxUses": 0, "requireApproval": true}),
			unused:   n.token(map[string]any{}),
		}
		name := func(s string) string { return fmt.Sprintf("%s-%d", s, i) }
		f.keeper = newLaptop(t, f.plain.Link, name("keeper")).enroll()
		f.leaver = newLaptop(t, f.plain.Link, name("leaver")).enroll()
		f.victim = newLaptop(t, f.plain.Link, name("victim")).enroll()
		f.pending = newLaptop(t, f.approval.Link, name("pending")).enroll()
		f.again = n.token(map[string]any{"device": f.keeper.device.ID}).Link
		l, got := browser(name("browser"))
		if got.status != http.StatusCreated {
			t.Fatal(got.status, string(got.body))
		}
		f.code = l.activationCode(got)
		fixtures[state] = f
		links[state] = f.plain.Link
	}

	for i, state := range states {
		t.Run(state, func(t *testing.T) {
			n.t = t
			f := fixtures[state]
			for _, l := range []*testLaptop{f.keeper, f.leaver, f.victim, f.pending} {
				l.t = t
			}
			newSeat, newPending, token := http.StatusCreated, http.StatusCreated, http.StatusCreated
			reason := ""
			refused := http.StatusPaymentRequired
			switch state {
			case valid:
			case full:
				install(key(n.devices().Enrollment.InUse - 1))
				newSeat, reason = refused, api.DeviceSeatsLimitReached
			case noNumber:
				install(key(0))
				newSeat, newPending, token, reason = refused, refused, refused, api.DeviceSeatsNotIncluded
			case lapsed:
				install(key(100))
				shift.Store(int64(license.Grace + 48*time.Hour))
				newSeat, newPending, token, reason = refused, refused, refused, api.DeviceSeatsExpired
			case removed:
				stop()
				if err := os.Remove(filepath.Join(cfg.Node.DataDir, license.FileName)); err != nil {
					t.Fatal(err)
				}
				startLicensedMount(t, cfg, "")
				again := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
				n.client, n.csrf = again.client, again.csrf
				n.awaitListener(api.DeviceListenerListening)
				newSeat, newPending, token, reason = refused, refused, refused, api.DeviceSeatsNoLicense
			}
			status := func(what string, got deviceAnswer, want int) {
				t.Helper()
				if got.status != want {
					t.Errorf("%s: status %d, want %d: %s", what, got.status, want, got.body)
				}
			}
			ok := func(created int) int { // for the operations that answer 200 instead of 201
				if created == http.StatusCreated {
					return http.StatusOK
				}
				return created
			}
			machine := func(s string) string { return fmt.Sprintf("%s-%d", s, i) }

			// New devices. First, because some of the rest gives a seat back.
			if e := n.devices().Enrollment; e.Reason != reason || e.Allowed != (token == http.StatusCreated) {
				t.Errorf("enrollment %+v, want the reason %q", e, reason)
			}
			status("enroll", settled(newLaptop(t, f.plain.Link, machine("new")).enrollOnce), newSeat)
			pending := n.device(f.pending.device.ID)
			approve := n.do(http.MethodPost, "/devices/"+pending.ID+"/approve", map[string]any{"uid": pending.UID})
			status("approve", approve, ok(newSeat))
			if newSeat == refused && !strings.Contains(string(approve.body), api.KeyLicense) {
				t.Errorf("the administrator gets no way out: %s", approve.body)
			}
			status("activate", n.do(http.MethodPost, "/devices/activation", map[string]any{"code": f.code}), ok(newSeat))
			batch := n.do(http.MethodPost, "/devices/batch", map[string]any{"action": "approve", "items": []map[string]any{{"id": pending.ID, "uid": pending.UID}}})
			if batch.status != http.StatusOK || newSeat == refused && !strings.Contains(string(batch.body), `"success":[]`) {
				t.Errorf("batch approval: %d %s", batch.status, batch.body)
			}
			status("enroll with approval", settled(newLaptop(t, f.approval.Link, machine("asks")).enrollOnce), newPending)
			status("start a browser enrollment", settled(newLaptop(t, links[state], machine("starts")).browser), newPending)
			status("create a link", n.do(http.MethodPost, "/devices/tokens", map[string]any{}), token)

			// Devices that exist.
			f.keeper.resolves()
			_, config := f.keeper.getConfig()
			status("config", config, http.StatusOK)
			status("status", settled(f.keeper.sendStatus), http.StatusNoContent)
			for _, path := range []string{"/devices", "/devices/" + f.keeper.device.ID, "/devices/tokens", "/devices/setup", "/devices/own", "/devices/" + f.keeper.device.ID + "/removal-code"} {
				status("GET "+path, n.do(http.MethodGet, path, nil), http.StatusOK)
			}
			edit := func(what string, change map[string]any) {
				t.Helper()
				d := n.device(f.keeper.device.ID)
				change["uid"], change["resourceVersion"] = d.UID, d.ResourceVersion
				status(what, n.do(http.MethodPatch, "/devices/"+d.ID, change), http.StatusOK)
			}
			edit("edit", map[string]any{"displayName": "Of the keeper", "owner": "admin"})
			edit("disable", map[string]any{"state": "disabled"})
			f.keeper.refused(deviceproto.RefusalDisabled)
			edit("enable", map[string]any{"state": "active"})
			f.keeper.resolves()
			another := n.do(http.MethodPost, "/devices/tokens", map[string]any{"device": f.keeper.device.ID})
			status("create a link for a device", another, http.StatusCreated)
			again := newLaptop(t, f.again, machine("keeper"))
			status("enroll a device again", settled(again.enrollOnce), http.StatusOK)
			again.resolves()
			if f.leaver.resolves(); state != valid {
				f.leaver.leave()
				f.leaver.refused(deviceproto.RefusalUnknown)
			}
			status("revoke", n.do(http.MethodDelete, "/devices/"+f.victim.device.ID, nil), http.StatusNoContent)
			f.victim.refused(deviceproto.RefusalUnknown)
			status("revoke an own device", n.do(http.MethodDelete, "/devices/own/"+f.keeper.device.ID, nil), http.StatusNoContent)
			status("delete a link", n.do(http.MethodDelete, "/devices/tokens/"+f.unused.ID, nil), http.StatusNoContent)

			// Nothing else of the server depends on the number of devices (10.3).
			got := deviceDo(t, n.client, http.MethodGet, n.base+"/license", nil, nil)
			if reason == api.DeviceSeatsLimitReached && (!bytes.Contains(got.body, []byte(`"overLimit":false`)) || bytes.Contains(got.body, []byte(`"devicesInUse":0`))) {
				t.Errorf("%s", got.body)
			}
		})
	}
}

// TestRunServeDevicesPortInUse: the listener says what is wrong, the node goes on, and the
// next change of the settings tries again.
func TestRunServeDevicesPortInUse(t *testing.T) {
	cfg := devicesConfig(t)
	taken, err := net.Listen("tcp", cfg.Listeners.Devices.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	startLicensedMount(t, cfg, deviceSeatsKey(t, 5))
	n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	endpoint := map[string]any{"enabled": true, "endpoints": []map[string]any{{"id": "home", "dns": "https://" + cfg.Listeners.Devices.Address + deviceproto.DNSPath, "scope": "lan"}}}
	n.await(http.MethodPatch, "/settings", map[string]any{"devices": endpoint}, http.StatusOK, nil)
	if setup := n.awaitListener(api.DeviceListenerFailed); !strings.Contains(setup.Listener.Error, "in use") {
		t.Fatalf("%+v", setup.Listener)
	}
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address) // DNS is not touched
	eventually(t, 10*time.Second, "the message", func() bool {
		return bytes.Contains(n.do(http.MethodGet, "/info/messages", nil).body, []byte("DevicesListenerFailed"))
	})
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
	n.await(http.MethodPatch, "/settings", map[string]any{"devices": map[string]any{"recordAddress": false}}, http.StatusOK, nil)
	n.awaitListener(api.DeviceListenerListening)
	if got := n.do(http.MethodGet, "/info/messages", nil); bytes.Contains(got.body, []byte("DevicesListenerFailed")) {
		t.Errorf("%s", got.body)
	}
}

// TestRunServeDevicesKeyRotation changes the encryption key as the documentation says: new
// key with the old one beside it, and later the new one alone. The laptop learns the new
// pin in between and never enrolls again.
func TestRunServeDevicesKeyRotation(t *testing.T) {
	cfg := devicesConfig(t)
	key := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	license := deviceSeatsKey(t, 5)
	stop := startLicensedMount(t, cfg, license)
	n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	before := n.turnOn(cfg.Listeners.Devices.Address, nil)
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)
	l := newLaptop(t, n.token(map[string]any{}).Link, "bobs-laptop").enroll()
	old := l.resolves().tag
	stop()

	restart := func(now, previous string) *deviceAdmin {
		t.Helper()
		t.Setenv(keys.EnvKey, now)
		t.Setenv(keys.EnvPreviousKey, previous)
		stop = startLicensedMount(t, cfg, license)
		n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
		n.awaitListener(api.DeviceListenerListening)
		l.transport.CloseIdleConnections()
		return n
	}
	n = restart(key(21), key(8))
	during := n.awaitListener(api.DeviceListenerListening)
	if len(before.Pins) != 1 || len(during.Pins) != 2 || !slices.Contains(during.Pins, before.Pins[0]) || during.Instance != before.Instance {
		t.Fatalf("%v %v", before.Pins, during.Pins)
	}
	if tag := l.resolves().tag; tag == old { // still with the pin of its link
		t.Fatal("the device is not told that there is a new config")
	}
	got, _ := l.getConfig()
	if !slices.Contains(got.Pins, during.Pins[0]) || !slices.Contains(got.Pins, during.Pins[1]) {
		t.Fatalf("%v, want %v", got.Pins, during.Pins)
	}
	l.transport.TLSClientConfig = pinnedTLS(got.Pins)
	stop()

	n = restart(key(21), "")
	if after := n.awaitListener(api.DeviceListenerListening); len(after.Pins) != 1 || after.Pins[0] == before.Pins[0] {
		t.Fatal(after.Pins)
	}
	l.resolves()
	if late := newLaptop(t, n.token(map[string]any{}).Link, "annas-laptop").enroll(); late.device.Name != "annas-laptop" {
		t.Fatal(late.device)
	}
}

// TestRunServeDevicesNewStoreSameServer replaces the store but not the encryption key. The
// devices are gone, but with the saved identity they are told so by the same server and do
// not take it for another one (dev-docs/device-agent.md 7.6).
func TestRunServeDevicesNewStoreSameServer(t *testing.T) {
	cfg := devicesConfig(t)
	license := deviceSeatsKey(t, 5)
	stop := startLicensedMount(t, cfg, license)
	n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	instance := n.awaitListener(api.DeviceListenerOff).Instance
	n.turnOn(cfg.Listeners.Devices.Address, map[string]any{"instance": instance})
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)
	l := newLaptop(t, n.token(map[string]any{}).Link, "bobs-laptop").enroll()
	l.resolves()
	stop()

	cfg.Node.DataDir = t.TempDir()
	startLicensedMount(t, cfg, license)
	n = newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	if other := n.awaitListener(api.DeviceListenerOff); other.Instance == instance || other.Instance == "" {
		t.Fatalf("this is the old store: %+v", other)
	}
	n.turnOn(cfg.Listeners.Devices.Address, map[string]any{"instance": instance})
	l.transport.CloseIdleConnections()
	l.refused(deviceproto.RefusalUnknown)
	got := l.call(http.MethodGet, deviceproto.PathHello, l.secret, nil)
	if got.status != http.StatusUnauthorized { // the link is unknown as well
		t.Fatal(got.status, string(got.body))
	}
	fresh := newLaptop(t, n.token(map[string]any{}).Link, "bobs-laptop")
	hello, err := deviceproto.DecodeHello(fresh.call(http.MethodGet, deviceproto.PathHello, fresh.secret, nil).body)
	if err != nil || hello.Instance != instance || fresh.bundle.Instance != instance {
		t.Fatal(err, hello)
	}
	fresh.enroll().resolves()
	var check api.DeviceCheck
	n.await(http.MethodPost, "/devices/setup/check", nil, http.StatusOK, &check)
	if len(check.Results) != 1 || check.Results[0].Result != api.DeviceCheckOK {
		t.Fatalf("%+v", check)
	}
}

// TestRunServeDevicesOtherWays uses HTTP/3 and the agent API of the API server.
func TestRunServeDevicesOtherWays(t *testing.T) {
	n := startDevicesNode(t, 5, func(cfg *config.Config) { cfg.Listeners.Devices.HTTP3 = true })
	if !n.setup.Listener.HTTP3 {
		t.Fatalf("%+v", n.setup.Listener)
	}
	l := n.laptop("bobs-laptop").enroll()
	quic := &http3.Transport{TLSClientConfig: pinnedTLS(l.bundle.Pins)}
	defer func() { _ = quic.Close() }()
	got, err := deviceQuery(t.Context(), &http.Client{Transport: quic, Timeout: 20 * time.Second}, l.dns, devicesName, l.wire)
	if err != nil || got.address() != devicesAddress || got.tag == "" {
		t.Fatal(err, got)
	}
	if d := n.device(l.device.ID); d.Status == nil || d.Status.Transport != "doh3" {
		t.Fatalf("%+v", d.Status)
	}

	// Behind a reverse proxy the agent uses the API server with a public certificate.
	other := n.laptop("annas-laptop").at("http://" + n.cfg.Listeners.API.Address)
	other.dns = "https://" + n.cfg.Listeners.Devices.Address + deviceproto.DNSPath
	other.enroll().resolves()
	if cfg, answer := other.getConfig(); answer.status != http.StatusOK || cfg.Device.ID != other.device.ID {
		t.Fatal(answer.status, string(answer.body))
	}
	// A session or an API token opens nothing there, and the agent's credential nothing else.
	if got := deviceDo(t, n.client, http.MethodGet, "http://"+n.cfg.Listeners.API.Address+deviceproto.BasePath+deviceproto.PathConfig, nil, nil); got.status != http.StatusNotFound || len(got.body) != 0 {
		t.Fatal(got.status, string(got.body))
	}
	for _, path := range []string{"/devices", "/settings", "/devices/own"} {
		got := deviceDo(t, http.DefaultClient, http.MethodGet, n.base+path, nil, func(h http.Header) { h.Set("Authorization", "Bearer "+other.wire) })
		if got.status != http.StatusUnauthorized {
			t.Errorf("GET %s with the credential of a device: %d", path, got.status)
		}
	}
	// The devices listener has the agent API and DNS, and nothing of the API.
	for _, path := range []string{"/", "/api/v1/devices", "/metrics", "/healthz", "/.well-known/security.txt"} {
		if got := deviceDo(t, l.http, http.MethodGet, "https://"+n.cfg.Listeners.Devices.Address+path, nil, nil); got.status != http.StatusNotFound || len(got.body) != 0 {
			t.Errorf("%s on the devices listener: %d %q", path, got.status, got.body)
		}
	}
}

// TestAgentRequestOutlivesListenerLimits: a machine that waits for the publication of its
// enrollment gets the answer although the listener ends a DNS exchange much earlier.
func TestAgentRequestOutlivesListenerLimits(t *testing.T) {
	slow := withAgentDeadline(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusTeapot)
			return
		}
		_, _ = w.Write(body)
	}))
	srv := httptest.NewUnstartedServer(slow)
	srv.EnableHTTP2 = true
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 100*time.Millisecond, 100*time.Millisecond
	srv.StartTLS()
	defer srv.Close()
	got := deviceDo(t, srv.Client(), http.MethodPost, srv.URL, "a", nil)
	if got.status != http.StatusOK || string(got.body) != `"a"` {
		t.Fatal(got.status, string(got.body))
	}
}
