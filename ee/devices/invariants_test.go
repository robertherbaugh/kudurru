package devices

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// TestEveryPathInEveryState is the table of dev-docs/device-agent.md 5.9 with the errors
// of 5.10: each path with a credential in each state.
func TestEveryPathInEveryState(t *testing.T) {
	paths := []struct{ method, path, body string }{
		{"GET", "/hello", ""}, {"GET", "/config", ""}, {"POST", "/status", specStatus}, {"POST", "/rotate", specRotate}, {"DELETE", "/device", ""},
	}
	single := devicev1.DeviceTokenSpec{MaxUses: 1}
	for name, tc := range map[string]struct {
		credential func(w *world) string
		want       [5]string // in the order of paths
	}{
		"active": {func(w *world) string { return w.enrolled("a", single).credential },
			[5]string{"200 ", "200 ", "204 ", "409 rotation_not_due", "204 "}},
		"due": {func(w *world) string { m := w.enrolled("a", single); w.age(); return m.credential },
			[5]string{"200 ", "200 ", "204 ", "200 ", "204 "}},
		"pending": {func(w *world) string {
			return w.enrolled("a", devicev1.DeviceTokenSpec{RequireApproval: true}).credential
		}, [5]string{"200 ", "403 device_pending", "403 device_pending", "403 device_pending", "204 "}},
		"browser code open": {func(w *world) string {
			w.configure(turnBrowserOn)
			m := newMachine("a")
			w.enroll(m, "").want(201, "")
			return m.credential
		}, [5]string{"200 ", "403 device_unconfirmed", "403 device_pending", "403 device_pending", "204 "}},
		"browser code expired": {func(w *world) string {
			w.configure(turnBrowserOn)
			m := newMachine("a")
			w.enroll(m, "").want(201, "")
			w.wait(deviceproto.ActivationSeconds * time.Second)
			return m.credential
		}, [5]string{"401 device_unknown", "401 device_unknown", "401 device_unknown", "401 device_unknown", "401 device_unknown"}},
		"disabled": {func(w *world) string { return w.disabled("a").credential },
			[5]string{"200 ", "403 device_disabled", "403 device_disabled", "403 device_disabled", "403 device_disabled"}},
		"expired": {func(w *world) string { return w.rotatedOut("a") },
			[5]string{"200 ", "403 device_expired", "403 device_expired", "403 device_expired", "403 device_expired"}},
		"revoked": {func(w *world) string {
			m := w.enrolled("a", single)
			if err := w.service.RevokeDevice(context.Background(), m.deviceID()); err != nil {
				t.Error(err)
			}
			return m.credential
		}, [5]string{"401 device_unknown", "401 device_unknown", "401 device_unknown", "401 device_unknown", "401 device_unknown"}},
		"from a file": {func(w *world) string { w.fromFile(specID, "file"); w.age(); return specFirst },
			[5]string{"200 ", "200 ", "204 ", "503 read_only", "503 read_only"}},
		"at the limit": {func(w *world) string {
			m := w.enrolled("a", single)
			for range deviceproto.RequestsPerDeviceMinute {
				w.call(request{method: "GET", path: "/hello", auth: m.credential}).want(200, "")
			}
			return m.credential
		}, [5]string{"429 rate_limited", "429 rate_limited", "429 rate_limited", "429 rate_limited", "429 rate_limited"}},
	} {
		for i, p := range paths {
			t.Run(name+p.path, func(t *testing.T) {
				w := newWorld(t)
				credential := tc.credential(w)
				a := w.call(request{method: p.method, path: p.path, auth: credential, body: p.body})
				if got := fmt.Sprint(a.status, " ", a.key()); got != tc.want[i] {
					t.Errorf("%s %s, want %s", got, a.body, tc.want[i])
				}
				if a.header.Get("Cache-Control") != "no-store" || (a.status == http.StatusTooManyRequests) != (a.header.Get("Retry-After") != "" && a.status != http.StatusServiceUnavailable) {
					t.Errorf("header %v", a.header)
				}
				if name == "from a file" && p.path == "/config" && !strings.Contains(string(a.body), `"rotate":false`) {
					t.Errorf("a device from a file is asked for something it cannot do: %s", a.body)
				}
				// The method and the format are checked on every path that has them.
				if name != "active" {
					return
				}
				w = newWorld(t)
				credential = tc.credential(w)
				for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
					if method == p.method {
						continue
					}
					if a := w.call(request{method: method, path: p.path, auth: credential, body: p.body}); a.status != 405 || a.header.Get("Allow") != p.method || len(a.body) != 0 {
						t.Errorf("%s: %d %s", method, a.status, a.body)
					}
				}
				a = w.call(request{method: p.method, path: p.path, auth: credential, body: p.body, header: map[string]string{"Kudurru-Agent-Format": "7"}})
				if formatted := p.path != "/hello" && p.path != "/device"; formatted != (a.key() == deviceproto.ErrKeyFormatUnsupported) {
					t.Errorf("another format: %d %s", a.status, a.body)
				}
			})
		}
	}
}

// TestInvariants lets strangers, laptops and administrators do what they like in any
// order, while writes meet conflicts and break off, and checks after every step what
// must hold whatever happened: the seats, the names, the uses of a link, and that nobody
// but an administrator makes a device active that waits or is disabled.
func TestInvariants(t *testing.T) {
	for _, kube := range []bool{false, true} {
		for seed := range uint64(60) {
			t.Run(fmt.Sprintf("kubernetes=%t/%d", kube, seed), func(t *testing.T) {
				invariants(t, kube, rand.New(rand.NewPCG(seed, 7))) //nolint:gosec // G404: the same steps every time
			})
		}
	}
}

func invariants(t *testing.T, kube bool, r *rand.Rand) {
	const seats = 4
	ctx := context.Background()
	w := newWorld(t)
	w.kube, w.seats = kube, seats
	w.configure(turnBrowserOn)
	w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(24 * time.Hour) })
	w.broken = func(string) error {
		switch n := r.IntN(100); {
		case n < 4:
			return store.ErrConflict
		case n < 8:
			return errors.New("the connection to the store broke")
		}
		return nil
	}

	uses := map[string]int{} // by token ID
	var tokens []string
	for i := range 6 {
		spec := devicev1.DeviceTokenSpec{MaxUses: []int{1, 1, 3}[i%3], RequireApproval: i%2 == 1, ReplaceSameMachine: i >= 3}
		tokens = append(tokens, w.addToken(spec))
		uses[tokens[i][4:16]] = spec.MaxUses
	}
	var machines []*machine
	for i := range 12 {
		m := newMachine(fmt.Sprintf("pc%d", i%3))
		m.id = fmt.Sprint(i % 5)
		machines = append(machines, m)
	}
	some := func() string {
		all := w.devices()
		if len(all) == 0 {
			return "aaaaaaaaaaaa"
		}
		return all[r.IntN(len(all))].Name
	}
	made := map[string]map[string]bool{} // token ID to UIDs of its devices
	before := map[string]devicev1.DeviceState{}
	for step := range 150 {
		m := machines[r.IntN(len(machines))]
		id, op := some(), r.IntN(12)
		uid := ""
		for _, d := range w.devices() {
			if d.Name == id {
				uid = string(d.UID)
			}
		}
		item := []api.DeviceBatchItem{{ID: id, UID: uid}}
		allowed := "" // the device that this step may activate
		switch op {
		case 0, 1, 2, 3:
			w.enroll(m, tokens[r.IntN(len(tokens))])
		case 4:
			w.enroll(m, "")
		case 5:
			_ = w.service.RevokeDevice(ctx, id)
		case 6:
			allowed = id
			_, _ = w.service.BatchDevices(ctx, api.DeviceBatch{Action: "approve", Items: item}, admin)
		case 7:
			_, _ = w.service.BatchDevices(ctx, api.DeviceBatch{Action: "disable", Items: item}, admin)
		case 8:
			allowed = id
			_, _ = w.service.BatchDevices(ctx, api.DeviceBatch{Action: "enable", Items: item}, admin)
		case 9:
			next := machines[r.IntN(len(machines))]
			if r.IntN(2) == 0 {
				next = newMachine("x")
			}
			w.rotate(m, next.credential)
		case 10:
			w.call(request{method: "DELETE", path: "/device", auth: m.credential})
		case 11:
			w.wait(time.Duration(r.IntN(30)) * time.Hour)
			_ = w.service.Janitor(ctx)
		}
		w.wait(time.Duration(r.IntN(120)) * time.Second)

		counted, names, credentials := 0, map[string]string{}, map[string]string{}
		now := map[string]devicev1.DeviceState{}
		for _, d := range w.devices() {
			if d.Counts() {
				counted++
			}
			key := string(d.UID)
			now[key] = d.Spec.State
			if was, ok := before[key]; ok && was != d.Spec.State && d.Spec.State == devicev1.StateActive && d.Name != allowed {
				t.Errorf("step %d, op %d: %s went from %s to active", step, op, d.Name, was)
			}
			if via, ok := strings.CutPrefix(d.Spec.EnrolledVia, devicev1.ViaTokenPrefix); ok {
				if made[via] == nil {
					made[via] = map[string]bool{}
				}
				made[via][key] = true
			}
			if d.Lapsed(w.clock()) {
				continue
			}
			if other, ok := names[d.Spec.Name]; ok {
				t.Errorf("step %d, op %d: %s and %s have the name %s", step, op, d.Name, other, d.Spec.Name)
			}
			names[d.Spec.Name] = d.Name
			for _, c := range d.Spec.Credentials {
				if other, ok := credentials[c.ID]; ok {
					t.Errorf("step %d, op %d: %s and %s have the credential %s", step, op, d.Name, other, c.ID)
				}
				credentials[c.ID] = d.Name
			}
			if len(d.Spec.Credentials) > devicev1.MaxCredentials || !slices.ContainsFunc(d.Spec.Credentials, func(c devicev1.DeviceCredential) bool { return c.ExpiresAt == nil }) {
				t.Errorf("step %d, op %d: credentials %+v", step, op, d.Spec.Credentials)
			}
		}
		if counted > seats {
			t.Errorf("step %d, op %d: %d devices on %d seats", step, op, counted, seats)
		}
		for token, uids := range made {
			if len(uids) > uses[token] {
				t.Errorf("step %d, op %d: a link for %d uses enrolled %d devices", step, op, uses[token], len(uids))
			}
		}
		if t.Failed() {
			return
		}
		before = now
	}
}
