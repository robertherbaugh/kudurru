package devices

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/store"
)

func ptr[T any](v T) *T { return &v }

func (w *world) group(name string, s *v1alpha1.DeviceSettings) string {
	w.add(&v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}, Spec: v1alpha1.ClientGroupSpec{Devices: s}})
	return "default/" + name
}

// item names a device as the dashboard read it.
func (w *world) item(id string) api.DeviceBatchItem {
	return api.DeviceBatchItem{ID: id, UID: string(w.device(id).UID)}
}

// edit is a change of a device as the dashboard read it.
func (w *world) edit(id string, change api.DeviceUpdate) (*api.DeviceInfo, error) {
	d := w.device(id)
	change.UID, change.ResourceVersion = string(d.UID), d.ResourceVersion
	return w.service.UpdateDevice(context.Background(), id, change)
}

func (w *world) fromFile(id, name string) *devicev1.Device {
	d := &devicev1.Device{ObjectMeta: metav1.ObjectMeta{Name: id}, Spec: devicev1.DeviceSpec{
		Name: name, Group: "default/default", State: devicev1.StateActive, Kind: "agent", Platform: "linux", EnrolledVia: "file",
		Credentials: []devicev1.DeviceCredential{{ID: id, Form: "header", SHA256: devicecred.Hash(specFirst)}},
	}}
	store.SetManagedBy(d, store.ManagerFile("/etc/kudurru/objects.d/a.yaml"))
	return w.add(d).(*devicev1.Device)
}

func TestListDevices(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	kids := w.group("kids", nil)
	w.enrolled("laptop", devicev1.DeviceTokenSpec{Owner: "Dana"})
	w.enrolled("Laptop", devicev1.DeviceTokenSpec{Owner: "robin", Group: kids})
	w.disabled("alpha")
	w.enrolled("beta", devicev1.DeviceTokenSpec{RequireApproval: true})
	w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	w.enroll(newMachine("gone"), "").want(201, "")
	w.wait(deviceproto.ActivationSeconds * time.Second) // it lapses

	names := func(f api.DeviceFilter) (string, *api.DevicePage) {
		t.Helper()
		p, err := w.service.ListDevices(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range p.Items {
			out = append(out, d.Name)
		}
		return strings.Join(out, " "), p
	}
	for _, tc := range []struct {
		filter api.DeviceFilter
		want   string
	}{
		{api.DeviceFilter{}, "alpha beta laptop laptop-2"},
		{api.DeviceFilter{State: "disabled"}, "alpha"},
		{api.DeviceFilter{State: "pending"}, "beta"},
		{api.DeviceFilter{Group: kids}, "laptop-2"},
		{api.DeviceFilter{Query: "LAPTOP"}, "laptop laptop-2"},
		{api.DeviceFilter{Query: "dana"}, "laptop"},
		{api.DeviceFilter{Query: "nobody"}, ""},
	} {
		if got, _ := names(tc.filter); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.filter, got, tc.want)
		}
	}
	after, all := "", []string{}
	for range 4 {
		got, p := names(api.DeviceFilter{Limit: 1, After: after})
		all, after = append(all, got), p.Next
	}
	if strings.Join(all, " ") != "alpha beta laptop laptop-2" || after != "" {
		t.Errorf("pages %v, then %q", all, after)
	}
	_, p := names(api.DeviceFilter{})
	if e := p.Enrollment; !e.Allowed || e.InUse != 3 || e.Limit != 100 || e.Reason != "" {
		t.Errorf("enrollment %+v", e)
	}
	if data, _ := json.Marshal(p); strings.Contains(string(data), "sha256") || strings.Contains(string(data), w.device(p.Items[0].ID).Spec.Credentials[0].SHA256) {
		t.Errorf("a digest is in the list: %s", data)
	}
}

func TestSeats(t *testing.T) {
	w := newWorld(t)
	w.enrolled("a", devicev1.DeviceTokenSpec{})
	devices := w.devices()
	for name, tc := range map[string]struct {
		status  license.Status
		allowed bool
		reason  string
	}{
		"free":         {license.Status{State: license.StateActive, Devices: 2, Features: []license.Feature{license.FeatureDevices}}, true, ""},
		"full":         {license.Status{State: license.StateGrace, Devices: 1, Features: []license.Feature{license.FeatureDevices}}, true, "limit_reached"},
		"none":         {license.Status{State: license.StateCommunity}, false, "no_license"},
		"expired":      {license.Status{State: license.StateExpired}, false, "expired"},
		"invalid":      {license.Status{State: license.StateInvalid}, false, "invalid"},
		"not included": {license.Status{State: license.StateActive}, false, "not_included"},
	} {
		w.service.opts.License = statusLicense{fakeLicense{w}, tc.status}
		got := w.service.seats(devices)
		if got.Allowed != tc.allowed || got.Reason != tc.reason || got.InUse != 1 || got.Limit != tc.status.Devices {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

type statusLicense struct {
	fakeLicense
	status license.Status
}

func (l statusLicense) Status() license.Status { return l.status }

// TestMergedStatus: the newest sighting and the newest report win, and a node that does
// not answer makes the answer partial.
func TestMergedStatus(t *testing.T) {
	w := newWorld(t)
	m := w.enrolled("a", devicev1.DeviceTokenSpec{})
	w.call(request{method: "POST", path: "/status", auth: m.credential, body: specStatus})
	w.others = []NodeStatus{
		{Node: "dns2", Devices: []devicestatus.Entry{{ID: m.deviceID(), LastSeen: specTime.Add(time.Minute), Address: "203.0.113.9", Transport: "doh", OutsideSeen: specTime.Add(time.Minute)}}},
		{Node: "dns3", Err: errors.New("no answer in 2s")},
	}
	info, err := w.service.GetDevice(context.Background(), m.deviceID())
	if err != nil {
		t.Fatal(err)
	}
	s := info.Status
	if s == nil || s.Node != "dns2" || s.Address != "203.0.113.9" || s.Transport != "doh" || s.Protection != "protected" || s.Endpoint != "home" ||
		len(s.Endpoints) != 2 || len(s.Gaps) != 1 || len(s.Tamper) != 1 || s.Since == nil {
		t.Errorf("status %+v", s)
	}
	page, err := w.service.ListDevices(context.Background(), api.DeviceFilter{})
	if err != nil || !page.Partial || len(page.Nodes) != 3 || page.Nodes[2].OK || page.Nodes[2].Error == "" || !page.Nodes[0].OK {
		t.Errorf("page %+v, %v", page, err)
	}
	w.others = nil
	if other, _ := w.service.GetDevice(context.Background(), w.enrolled("b", devicev1.DeviceTokenSpec{}).deviceID()); other.Status == nil || other.Status.Protection != "" || other.Status.Gaps == nil {
		t.Errorf("a device without a report: %+v", other.Status)
	}
	w.service.opts.Status = nil
	if other, _ := w.service.GetDevice(context.Background(), m.deviceID()); other.Status != nil {
		t.Errorf("status %+v without a registry", other.Status)
	}
}

func TestUpdateDevice(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		id, other := w.enrolled("a", devicev1.DeviceTokenSpec{}).deviceID(), w.enrolled("b", devicev1.DeviceTokenSpec{}).deviceID()
		pending := w.enrolled("p", devicev1.DeviceTokenSpec{RequireApproval: true}).deviceID()
		kids := w.group("kids", nil)
		w.audits = nil

		info, err := w.edit(id, api.DeviceUpdate{Name: ptr("danas"), DisplayName: ptr("Dana's"), Owner: ptr("dana"), Group: ptr(kids)})
		if err != nil || info.Name != "danas" || info.DisplayName != "Dana's" || info.Owner != "dana" || info.Group != kids || info.State != "active" {
			t.Fatalf("%+v, %v", info, err)
		}
		commits := w.committed()
		if _, err := w.edit(id, api.DeviceUpdate{Name: ptr("danas"), State: ptr("active")}); err != nil || w.committed() != commits {
			t.Errorf("a change of nothing: %v, %d commits", err, w.committed()-commits)
		}
		if info, err := w.edit(id, api.DeviceUpdate{State: ptr("disabled")}); err != nil || info.State != "disabled" {
			t.Errorf("%+v, %v", info, err)
		}
		if info, err := w.edit(id, api.DeviceUpdate{State: ptr("active"), Owner: ptr("")}); err != nil || info.State != "active" || info.Owner != "" {
			t.Errorf("%+v, %v", info, err)
		}
		if got := w.actions(); !slices.Equal(got, []string{"device.update", "device.disable", "device.enable", "device.update"}) {
			t.Errorf("audit actions %v", got)
		}
		if info, err := w.edit(pending, api.DeviceUpdate{Name: ptr("waits")}); err != nil || info.State != "pending" {
			t.Errorf("%+v, %v", info, err)
		}

		_, err = w.edit(pending, api.DeviceUpdate{State: ptr("active")})
		refused(t, err, 409, "conflict")
		_, err = w.edit(id, api.DeviceUpdate{Name: ptr("b")})
		refused(t, err, 409, "conflict")
		_, err = w.edit(id, api.DeviceUpdate{Group: ptr("default/none")})
		refused(t, err, 400, "invalid")
		_, err = w.edit(id, api.DeviceUpdate{Group: ptr("none")})
		refused(t, err, 400, "invalid")
		_, err = w.edit(id, api.DeviceUpdate{Owner: ptr("a\nb")})
		if e := apiError(t, err, 400, "invalid"); !strings.Contains(e.Body.Message, "spec.owner") {
			t.Errorf("message %q", e.Body.Message)
		}
		d := w.device(other)
		_, err = w.service.UpdateDevice(ctx, other, api.DeviceUpdate{UID: "another", ResourceVersion: d.ResourceVersion, Name: ptr("x")})
		refused(t, err, 409, "conflict")
		_, err = w.service.UpdateDevice(ctx, other, api.DeviceUpdate{UID: string(d.UID), ResourceVersion: "0", Name: ptr("x")})
		refused(t, err, 409, "conflict")
		_, err = w.service.UpdateDevice(ctx, "aaaaaaaaaaaa", api.DeviceUpdate{})
		refused(t, err, 404, "not_found")

		file := w.fromFile("ffffffffffff", "from-a-file")
		_, err = w.edit(file.Name, api.DeviceUpdate{Name: ptr("x")})
		refused(t, err, 409, "conflict")
		refused(t, w.service.RevokeDevice(ctx, file.Name), 409, "conflict")

		w.denied["write"] = true
		_, err = w.edit(id, api.DeviceUpdate{Name: ptr("x")})
		refused(t, err, 403, "forbidden")
	})
}

// TestOverNodeLimit: a stolen laptop can be cut off whatever the license says (10.3).
func TestOverNodeLimit(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := w.enrolled("a", devicev1.DeviceTokenSpec{}).deviceID()
	w.nodes = fmt.Errorf("%w: the cluster has 7 nodes and the license (state expired) allows 1", license.ErrNodeLimit)

	refuse := func(err error) {
		t.Helper()
		if e := apiError(t, err, 402, "license_required"); !strings.Contains(e.Body.Message, "7 nodes") || e.Body.Hint == nil {
			t.Errorf("an administrator learns neither the numbers nor the way out: %+v", e.Body)
		}
	}
	_, err := w.edit(id, api.DeviceUpdate{Name: ptr("x")})
	refuse(err)
	_, err = w.edit(id, api.DeviceUpdate{State: ptr("disabled"), Name: ptr("x")})
	refuse(err)
	if _, err := w.edit(id, api.DeviceUpdate{State: ptr("disabled")}); err != nil {
		t.Error(err)
	}
	_, err = w.edit(id, api.DeviceUpdate{State: ptr("active")})
	refuse(err)
	batch := func(action, group string) error {
		p, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: action, Group: group, Items: []api.DeviceBatchItem{w.item(id)}}, admin)
		if err == nil && len(p.Processed.Errors) > 0 {
			t.Errorf("%s: %+v", action, p.Processed.Errors)
		}
		return err
	}
	refuse(batch("enable", ""))
	refuse(batch("move", "default/default"))
	refuse(batch("approve", ""))
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{}, admin)
	refuse(err)
	if err := batch("disable", ""); err != nil {
		t.Error(err)
	}
	d := w.device(id)
	d.Spec.State = devicev1.StateActive
	w.add(d)
	if _, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: id}, admin); err != nil {
		t.Errorf("a link for an existing device: %v", err)
	}
	if err := batch("revoke", ""); err != nil {
		t.Error(err)
	}
}

func TestApproveDevice(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.seats = 2
		w.enrolled("a", devicev1.DeviceTokenSpec{})
		m := w.enrolled("p", devicev1.DeviceTokenSpec{RequireApproval: true, Owner: "dana"})
		id, kids := m.deviceID(), w.group("kids", nil)
		uid := string(w.device(id).UID)
		w.config(m).want(403, "device_pending")

		_, err := w.service.ApproveDevice(ctx, id, api.DeviceApproval{UID: "another"}, admin)
		refused(t, err, 409, "conflict")
		_, err = w.service.ApproveDevice(ctx, id, api.DeviceApproval{UID: uid, Name: ptr("a")}, admin)
		refused(t, err, 409, "conflict")
		_, err = w.service.ApproveDevice(ctx, id, api.DeviceApproval{UID: uid, Group: ptr("default/none")}, admin)
		refused(t, err, 400, "invalid")
		info, err := w.service.ApproveDevice(ctx, id, api.DeviceApproval{UID: uid, Name: ptr("robins"), Owner: ptr("robin"), Group: ptr(kids)}, admin)
		if err != nil || info.State != "active" || info.Name != "robins" || info.Owner != "robin" || info.Group != kids || info.ApprovedBy != "admin" {
			t.Fatalf("%+v, %v", info, err)
		}
		w.config(m).want(200, "")
		_, err = w.service.ApproveDevice(ctx, id, api.DeviceApproval{UID: uid}, admin)
		refused(t, err, 409, "conflict")

		// The third has no seat.
		next := w.enrolled("q", devicev1.DeviceTokenSpec{RequireApproval: true}).deviceID()
		_, err = w.service.ApproveDevice(ctx, next, api.DeviceApproval{UID: string(w.device(next).UID)}, admin)
		if e := apiError(t, err, 402, "license_required"); !strings.Contains(e.Body.Message, "2 devices are enrolled") {
			t.Errorf("message %q", e.Body.Message)
		}
		if w.device(next).Spec.State != devicev1.StatePending {
			t.Error("the refused device is not pending any more")
		}
	})
}

// TestBatch: one command for all items, and a failed item does not stop the others.
func TestBatch(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.seats = 3
		active := w.enrolled("a", devicev1.DeviceTokenSpec{}).deviceID()
		var items []api.DeviceBatchItem
		for i := range 4 {
			m := w.enrolled("p"+fmt.Sprint(i), devicev1.DeviceTokenSpec{RequireApproval: true})
			items = append(items, w.item(m.deviceID()))
		}
		missing := api.DeviceBatchItem{ID: "aaaaaaaaaaaa", UID: "x"}
		runs := len(w.commands)
		do := func(action, group string, items ...api.DeviceBatchItem) api.ProcessedItems {
			t.Helper()
			p, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: action, Group: group, Items: items}, admin)
			if err != nil {
				t.Fatal(err)
			}
			return p.Processed
		}
		// Two seats are free: the third and fourth are refused, one by one.
		got := do("approve", "", append(slices.Clone(items), w.item(active), missing)...)
		if len(got.Success) != 2 || len(got.Errors) != 4 || got.Success[0].Item != items[0].ID || got.Errors[0].Item != items[2].ID ||
			!strings.Contains(got.Errors[0].Error, "allows 3") || got.Errors[3].Item != missing.ID || got.Errors[3].Error != "device not found" {
			t.Errorf("approve: %+v", got)
		}
		if len(w.commands) != runs+1 || !slices.Equal(w.commands[runs].Verbs, []string{"write", "approve"}) {
			t.Errorf("commands %+v", w.commands[runs:])
		}
		if got := do("disable", "", items...); len(got.Success) != 2 || len(got.Errors) != 2 {
			t.Errorf("disable: %+v", got)
		}
		if got := do("move", w.group("kids", nil), items...); len(got.Success) != 4 {
			t.Errorf("move: %+v", got)
		}
		if got := do("enable", "", items[0], items[0]); len(got.Success) != 2 {
			t.Errorf("enable: %+v", got)
		}
		stale := items[1]
		stale.UID = "another"
		if got := do("revoke", "", items[0], stale); len(got.Success) != 1 || len(got.Errors) != 1 || !slices.Equal(w.forgot, []string{items[0].ID}) {
			t.Errorf("revoke: %+v, forgotten %v", got, w.forgot)
		}
		if v := w.commands[len(w.commands)-1].Verbs; !slices.Equal(v, []string{"write", "delete"}) {
			t.Errorf("verbs %v", v)
		}
		if _, err := w.service.BatchDevices(ctx, api.DeviceBatch{Action: "move", Group: "default/none", Items: items}, admin); err == nil {
			t.Error("moved into a group that does not exist")
		}
	})
}

// TestBatchConflict: another writer spoils one item on Kubernetes, where the others are
// stored, and the whole batch on SQLite, where nothing is.
func TestBatchConflict(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		a, b := w.item(w.enrolled("a", devicev1.DeviceTokenSpec{}).deviceID()), w.item(w.enrolled("b", devicev1.DeviceTokenSpec{}).deviceID())
		w.broken = func(write string) error {
			if write == "apply Device/"+a.ID {
				return store.ErrConflict
			}
			return nil
		}
		p, err := w.service.BatchDevices(context.Background(), api.DeviceBatch{Action: "disable", Items: []api.DeviceBatchItem{a, b}}, admin)
		if w.kube {
			if err != nil || len(p.Processed.Success) != 1 || len(p.Processed.Errors) != 1 || w.device(b.ID).Spec.State != "disabled" {
				t.Errorf("%+v, %v", p, err)
			}
			return
		}
		refused(t, err, 409, "conflict")
		if w.device(b.ID).Spec.State != "active" {
			t.Error("half of a batch was committed")
		}
	})
}

func TestTokens(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	made, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Description: "Dana", Owner: ptr("dana")}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if made.MaxUses != 1 || made.Uses != 0 || !made.ExpiresAt.Equal(specTime.Add(time.Hour)) || !made.ReplaceSameMachine || made.RequireApproval ||
		made.Group != "default/default" || made.Owner != "dana" || made.CreatedBy != "admin" || made.Device != "" || len(made.Warnings) != 0 || made.Warnings == nil {
		t.Errorf("token %+v", made)
	}
	if id, _, ok := devicecred.ParseToken(made.Secret); !ok || id != made.ID {
		t.Errorf("secret %q", made.Secret)
	}
	b, err := deviceproto.ParseBundle(made.Link)
	if err != nil || b.Token != made.Secret || b.Instance != specInstance || b.ExpiresAt != made.ExpiresAt.Unix() || !slices.Equal(b.Pins, []string{specPin}) || len(b.Endpoints) != 2 {
		t.Errorf("bundle %+v, %v", b, err)
	}
	if made.Link != "kudurru-agent://enroll#"+made.Bundle {
		t.Errorf("link %s", made.Link)
	}
	want := api.DeviceCommands{
		Linux:   "printf %s '" + made.Link + "' | sudo kudurru-agent enroll -",
		MacOS:   "printf %s '" + made.Link + "' | sudo '/Library/Kudurru Agent/kudurru-agent' enroll -",
		Windows: "'" + made.Link + "' | & \"$env:ProgramFiles\\Kudurru Agent\\kudurru-agent.exe\" enroll -",
		MSI:     "msiexec /i kudurru-agent_0.3.0_windows_x64_unsigned.msi /qn ENROLL_LINK=\"" + made.Bundle + "\"",
	}
	if made.Commands != want {
		t.Errorf("commands %+v", made.Commands)
	}
	w.enroll(newMachine("a"), made.Secret).want(201, "")

	w.wait(time.Minute)
	many, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{MaxUses: ptr(0), ExpiresIn: ptr("never"), RequireApproval: ptr(true)}, dana)
	if err != nil || many.ExpiresAt != nil || many.MaxUses != 0 || many.ReplaceSameMachine || !many.RequireApproval {
		t.Fatalf("%+v, %v", many, err)
	}
	if b, _ := deviceproto.ParseBundle(many.Bundle); b.ExpiresAt != 0 {
		t.Errorf("bundle %+v", b)
	}
	list, err := w.service.ListDeviceTokens(ctx)
	if err != nil || len(list) != 2 || list[0].ID != many.ID || list[1].Uses != 1 {
		t.Errorf("list %+v, %v", list, err)
	}

	for name, r := range map[string]api.DeviceTokenRequest{
		"never without uses":       {ExpiresIn: ptr("never")},
		"never for a device":       {ExpiresIn: ptr("never"), Device: specID},
		"no duration":              {ExpiresIn: ptr("soon")},
		"negative":                 {ExpiresIn: ptr("-1h")},
		"unknown group":            {Group: ptr("default/none")},
		"device and group":         {Device: specID, Group: ptr("default/default")},
		"device and owner":         {Device: specID, Owner: ptr("")},
		"device and uses":          {Device: specID, MaxUses: ptr(1)},
		"device and approval":      {Device: specID, RequireApproval: ptr(false)},
		"device and other machine": {Device: specID, ReplaceSameMachine: ptr(false)},
	} {
		if _, err := w.service.CreateDeviceToken(ctx, r, admin); err == nil {
			t.Errorf("%s: no error", name)
		} else if e := apiError(t, err, 400, "invalid"); e.Body.Message == "" {
			t.Errorf("%s: no message", name)
		}
	}
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: "aaaaaaaaaaaa"}, admin)
	refused(t, err, 404, "not_found")
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: w.disabled("d").deviceID()}, admin)
	refused(t, err, 409, "conflict")

	if err := w.service.DeleteDeviceToken(ctx, many.ID); err != nil {
		t.Fatal(err)
	}
	refused(t, w.service.DeleteDeviceToken(ctx, many.ID), 404, "not_found")
	if a := w.actions(); a[0] != "devicetoken.create" || a[len(a)-1] != "devicetoken.delete" {
		t.Errorf("audit actions %v", a)
	}

	// No link that leads nowhere.
	w.configure(func(c *config.Config) { c.Devices.Endpoints = nil })
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{}, admin)
	if e := apiError(t, err, 409, "conflict"); e.Body.Hint == nil {
		t.Error("no hint")
	}
	w.configure(func(c *config.Config) { c.Devices.Enabled = false })
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{}, admin)
	refused(t, err, 409, "conflict")
}

func TestTokenLimit(t *testing.T) {
	w := newWorld(t)
	for range devicev1.MaxTokens {
		w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
	}
	_, err := w.service.CreateDeviceToken(context.Background(), api.DeviceTokenRequest{}, admin)
	refused(t, err, 409, "conflict")
}

func TestAwayWarnings(t *testing.T) {
	w := newWorld(t)
	closed := w.group("closed", &v1alpha1.DeviceSettings{FailMode: v1alpha1.DeviceFailClosed})
	keys := func(list []api.DeviceWarning) string {
		out := []string{}
		for _, x := range list {
			out = append(out, x.Key)
		}
		return strings.Join(out, " ")
	}
	link := func(group string) string {
		t.Helper()
		made, err := w.service.CreateDeviceToken(context.Background(), api.DeviceTokenRequest{Group: &group}, admin)
		if err != nil {
			t.Fatal(err)
		}
		return keys(made.Warnings)
	}
	if got := link(closed); got != "" {
		t.Errorf("with a public endpoint: %s", got)
	}
	w.configure(func(c *config.Config) { c.Devices.Endpoints = c.Devices.Endpoints[:1]; c.Devices.Instance = "" })
	if a, b := link("default/default"), link(closed); a != "no_public_endpoint" || b != "closed_without_public_endpoint" {
		t.Errorf("warnings %q and %q", a, b)
	}
	setup, err := w.service.DeviceSetup(context.Background(), "")
	if err != nil || keys(setup.Warnings) != "no_public_endpoint closed_without_public_endpoint instance_not_saved" || setup.InstanceSaved || setup.Instance != specInstance {
		t.Errorf("setup %+v, %v", setup, err)
	}
}

// TestActivation: the person at the laptop confirms the code and becomes the owner.
func TestActivation(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		home := w.group("home", nil)
		w.configure(func(c *config.Config) {
			c.Devices.Enrollment.Browser = true
			c.Devices.Enrollment.Group = home
		})
		m := newMachine("Danas Laptop")
		r := w.enroll(m, "").enrolled(201)
		code := r.Activation.Code

		_, err := w.service.ApproveDevice(ctx, m.deviceID(), api.DeviceApproval{UID: string(w.device(m.deviceID()).UID)}, admin)
		refused(t, err, 409, "conflict") // nobody has said yet whose machine it is

		look, err := w.service.LookupDeviceActivation(ctx, " "+strings.ToLower(strings.ReplaceAll(code, "-", "")), dana)
		if err != nil || look.Hostname != "Danas Laptop" || look.Platform != "linux" || look.Address != laptop.String() || !look.CreatedAt.Equal(specTime) || !look.ExpiresAt.Equal(specTime.Add(10*time.Minute)) {
			t.Fatalf("%+v, %v", look, err)
		}

		// The laptop asks again and gets a new code; the old one is dead.
		w.wait(time.Minute)
		again := w.enroll(m, "").enrolled(200)
		if again.Activation.Code == code || again.Device != r.Device {
			t.Errorf("reply %+v", again)
		}
		_, err = w.service.ActivateDevice(ctx, code, dana)
		refused(t, err, 404, "not_found")
		code = again.Activation.Code

		info, err := w.service.ActivateDevice(ctx, code, dana) // the setting asks for an approval
		if err != nil || info.State != "pending" || info.Owner != "dana" || info.Group != "default/home" || info.ApprovedBy != "" {
			t.Fatalf("%+v, %v", info, err)
		}
		if waiting := w.enroll(m, "").enrolled(200); waiting.Activation != nil || waiting.Device.State != "pending" {
			t.Errorf("reply %+v", waiting)
		}
		w.wait(time.Hour) // it does not lapse any more
		if _, err := w.service.ApproveDevice(ctx, m.deviceID(), api.DeviceApproval{UID: info.UID}, admin); err != nil {
			t.Fatal(err)
		}
		if done := w.enroll(m, "").enrolled(200); done.Config == nil || done.Device.State != "active" {
			t.Errorf("reply %+v", done)
		}

		// Somebody who may approve needs no second step.
		n := newMachine("b")
		info, err = w.service.ActivateDevice(ctx, w.enroll(n, "").enrolled(201).Activation.Code, admin)
		if err != nil || info.State != "active" || info.Owner != "admin" || info.ApprovedBy != "admin" {
			t.Errorf("%+v, %v", info, err)
		}
		if v := w.commands[len(w.commands)-1].Verbs; !slices.Equal(v, []string{"own", "approve"}) {
			t.Errorf("verbs %v", v)
		}
		// Nor does anybody when the setting is off. The device is enrolled, not approved.
		w.configure(func(c *config.Config) { c.Devices.Enrollment.RequireApproval = false })
		w.wait(time.Minute)
		info, err = w.service.ActivateDevice(ctx, w.enroll(newMachine("c"), "").enrolled(201).Activation.Code, dana)
		if err != nil || info.State != "active" || info.ApprovedBy != "" {
			t.Errorf("%+v, %v", info, err)
		}
		if !slices.Contains(w.actions(), "device.activate") {
			t.Errorf("audit actions %v", w.actions())
		}

		// A code that has expired is a wrong code, and the record is free for a new start.
		w.wait(time.Minute)
		late := newMachine("late")
		code = w.enroll(late, "").enrolled(201).Activation.Code
		w.wait(deviceproto.ActivationSeconds * time.Second)
		w.config(late).want(401, "device_unknown")
		_, err = w.service.LookupDeviceActivation(ctx, code, dana)
		refused(t, err, 404, "not_found")
		_, err = w.service.ActivateDevice(ctx, code, dana)
		refused(t, err, 404, "not_found")
		if r := w.enroll(late, "").enrolled(201); r.Device.Name != "late" {
			t.Errorf("device %+v", r.Device)
		}
	})
}

// TestActivationTries: lookups and confirmations share 10 tries per minute and person.
func TestActivationTries(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for i := range activationTries {
		var err error
		if i%2 == 0 {
			_, err = w.service.LookupDeviceActivation(ctx, "AAAA-AAAA", dana)
		} else {
			_, err = w.service.ActivateDevice(ctx, "no code at all", dana)
		}
		refused(t, err, 404, "not_found")
	}
	_, err := w.service.ActivateDevice(ctx, "AAAA-AAAA", dana)
	if e := apiError(t, err, 429, "rate_limited"); e.GetHeaders().Get("Retry-After") != "60" {
		t.Errorf("Retry-After %q", e.GetHeaders().Get("Retry-After"))
	}
	_, err = w.service.LookupDeviceActivation(ctx, "AAAA-AAAA", admin)
	refused(t, err, 404, "not_found")
	w.wait(time.Minute)
	_, err = w.service.LookupDeviceActivation(ctx, "AAAA-AAAA", dana)
	refused(t, err, 404, "not_found")
}

func TestOwnDevices(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	mine := w.enrolled("a", devicev1.DeviceTokenSpec{Owner: "dana"}).deviceID()
	robins := w.enrolled("b", devicev1.DeviceTokenSpec{Owner: "robin"}).deviceID()
	nobodys := w.enrolled("c", devicev1.DeviceTokenSpec{}).deviceID()
	locked := w.enrolled("d", devicev1.DeviceTokenSpec{Owner: "dana", Group: w.group("field", &v1alpha1.DeviceSettings{Protected: true})}).deviceID()

	list, err := w.service.ListOwnDevices(ctx, dana)
	if err != nil || len(list) != 2 || list[0].ID != mine || list[1].ID != locked {
		t.Errorf("%+v, %v", list, err)
	}
	if list, err := w.service.ListOwnDevices(ctx, api.DeviceCaller{}); err != nil || len(list) != 0 {
		t.Errorf("a caller without a name owns %+v, %v", list, err)
	}
	for _, id := range []string{robins, nobodys, "aaaaaaaaaaaa"} {
		refused(t, w.service.RemoveOwnDevice(ctx, id, dana), 404, "not_found")
	}
	refused(t, w.service.RemoveOwnDevice(ctx, nobodys, api.DeviceCaller{}), 404, "not_found")
	refused(t, w.service.RemoveOwnDevice(ctx, locked, dana), 409, "conflict")
	w.seats, w.nodes = 0, license.ErrNodeLimit
	if err := w.service.RemoveOwnDevice(ctx, mine, dana); err != nil {
		t.Error(err)
	}
	if v := w.commands[len(w.commands)-1].Verbs; !slices.Equal(v, []string{"own"}) || !slices.Equal(w.forgot, []string{mine}) {
		t.Errorf("verbs %v, forgotten %v", v, w.forgot)
	}
}

func TestJanitor(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
		m := w.enrolled("a", devicev1.DeviceTokenSpec{})
		keep := w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1})
		w.addToken(devicev1.DeviceTokenSpec{MaxUses: 1, ExpiresAt: after(time.Hour)})
		w.fromFile("ffffffffffff", "from-a-file")
		tokens := func() int { l, _ := readTokens(ctx, w); return len(l) }
		run := func(devices, left, commands int) {
			t.Helper()
			before := len(w.commands)
			if err := w.service.Janitor(ctx); err != nil {
				t.Fatal(err)
			}
			if len(w.devices()) != devices || tokens() != left || len(w.commands)-before != commands {
				t.Errorf("%d devices, %d tokens, %d commands; want %d, %d, %d", len(w.devices()), tokens(), len(w.commands)-before, devices, left, commands)
			}
			if commands > 0 && !w.commands[before].Background {
				t.Error("not a background command")
			}
		}
		run(2, 3, 0)
		w.enroll(newMachine("b"), "").want(201, "")
		run(3, 3, 0)
		w.wait(10 * time.Minute)
		run(2, 3, 1)

		w.age()
		w.rotate(m, specSecond).want(200, "")
		run(2, 3, 0)
		w.wait(24 * time.Hour)
		run(2, 3, 1)
		if d := w.device(m.deviceID()); len(d.Spec.Credentials) != 1 || d.Spec.Credentials[0].ID != "r5dy7gsu4mqe" {
			t.Errorf("credentials %+v", d.Spec.Credentials)
		}
		w.wait(7 * 24 * time.Hour)
		run(2, 2, 1)
		if _, err := w.service.DeviceSetup(ctx, ""); err != nil {
			t.Error(err)
		}
		id, _, _ := devicecred.ParseToken(keep)
		_ = w.token(id)
	})
}

// parsePlist is a reader of XML property lists with the elements that a profile uses.
func parsePlist(data []byte) (any, error) {
	d := xml.NewDecoder(strings.NewReader(string(data)))
	var next func() (any, bool, error)
	next = func() (any, bool, error) {
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, false, err
			}
			switch e := tok.(type) {
			case xml.EndElement:
				return nil, true, nil
			case xml.StartElement:
				switch e.Name.Local {
				case "string", "integer", "key":
					var s string
					err := d.DecodeElement(&s, &e)
					return s, false, err
				case "array", "plist":
					list := []any{}
					for {
						v, end, err := next()
						if err != nil || end {
							return list, false, err
						}
						list = append(list, v)
					}
				case "dict":
					out := map[string]any{}
					for {
						k, end, err := next()
						if err != nil || end {
							return out, false, err
						}
						v, end, err := next()
						if err != nil || end {
							return nil, false, fmt.Errorf("the key %v has no value: %w", k, err)
						}
						out[k.(string)] = v
					}
				}
				return nil, false, fmt.Errorf("element %s", e.Name.Local)
			}
		}
	}
	v, _, err := next()
	return v, err
}

func TestAppleProfile(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.configure(func(c *config.Config) {
		c.Devices.Endpoints = append(slices.Clone(c.Devices.Endpoints),
			config.DeviceEndpoint{ID: "web", DNS: "https://dns.home.example/a&b/dns-query", Trust: "webpki", Scope: "public", Addresses: []string{"203.0.113.5", "2001:db8::5"}},
			config.DeviceEndpoint{ID: "plain", DNS: "https://dns.home.example/dns-query/", Trust: "webpki", Scope: "public"})
	})
	p, err := w.service.CreateDeviceProfile(ctx, api.DeviceProfileRequest{DisplayName: "Dana's <Phone>", Owner: "dana", Platform: "apple", Endpoint: "web"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if p.Filename != "dana-s-phone.mobileconfig" || p.ContentType != "application/x-apple-aspen-config" || p.Template != "" || p.Instructions != "" || p.Addresses == nil || len(p.Addresses) != 0 {
		t.Errorf("profile %+v", p)
	}
	if d := p.Device; d.Kind != "profile" || d.Platform != "other" || d.State != "active" || d.EnrolledVia != "profile" || d.Credentials[0].Form != "path" || d.Owner != "dana" {
		t.Errorf("device %+v", d)
	}
	data, err := base64.StdEncoding.DecodeString(p.ContentBase64)
	if err != nil {
		t.Fatal(err)
	}
	v, err := parsePlist(data)
	if err != nil {
		t.Fatalf("not a property list: %v\n%s", err, data)
	}
	top := v.([]any)[0].(map[string]any)
	payload := top["PayloadContent"].([]any)[0].(map[string]any)
	dns := payload["DNSSettings"].(map[string]any)
	if top["PayloadType"] != "Configuration" || top["PayloadVersion"] != "1" || payload["PayloadType"] != "com.apple.dnsSettings.managed" || dns["DNSProtocol"] != "HTTPS" || len(dns["ServerAddresses"].([]any)) != 2 {
		t.Errorf("profile %+v", top)
	}
	if top["PayloadUUID"] == payload["PayloadUUID"] || len(top["PayloadUUID"].(string)) != 36 || top["PayloadIdentifier"] == payload["PayloadIdentifier"] {
		t.Errorf("identifiers %+v", top)
	}
	link := dns["ServerURL"].(string)
	base, label, _ := strings.Cut(link, "/a&b/dns-query/")
	cred, _, ok := devicecred.FromLabel(label)
	if base != "https://dns.home.example" || !ok || cred.ID != p.Device.ID {
		t.Fatalf("ServerURL %s", link)
	}
	d := w.device(p.Device.ID)
	if hexDigest(cred.Sum) != d.Spec.Credentials[0].SHA256 || cred.Form.String() != d.Spec.Credentials[0].Form {
		t.Error("the credential of the profile is not that of the device")
	}
	// A path credential never opens the agent API.
	w.call(request{method: "GET", path: "/config", auth: label}).want(404, "")

	if p, err := w.service.CreateDeviceProfile(ctx, api.DeviceProfileRequest{DisplayName: "x", Platform: "apple", Endpoint: "plain"}, admin); err != nil {
		t.Error(err)
	} else if data, _ := base64.StdEncoding.DecodeString(p.ContentBase64); strings.Contains(string(data), "ServerAddresses") || strings.Contains(string(data), "query//") {
		t.Errorf("profile %s", data)
	}

	for endpoint, status := range map[string]int{"home": 409, "none": 409} {
		_, err := w.service.CreateDeviceProfile(ctx, api.DeviceProfileRequest{DisplayName: "x", Platform: "apple", Endpoint: endpoint}, admin)
		refused(t, err, status, "conflict")
	}
	_, err = w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Device: p.Device.ID}, admin)
	refused(t, err, 409, "conflict")
	if !slices.Contains(w.actions(), "device.profile") {
		t.Errorf("audit actions %v", w.actions())
	}
}

func TestWindowsProfile(t *testing.T) {
	w := newWorld(t, func(o *Options) {
		o.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "dns.home.example" {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{netip.MustParseAddr("::ffff:203.0.113.5")}, nil
		}
	})
	w.configure(func(c *config.Config) {
		c.Devices.Endpoints = []config.DeviceEndpoint{
			{ID: "web", DNS: "https://dns.home.example/dns-query", Trust: "webpki", Scope: "public"},
			{ID: "address", DNS: "https://[2001:db8::5]/dns-query", Trust: "webpki", Scope: "public"},
			{ID: "nowhere", DNS: "https://other.example/it's/dns-query", Trust: "webpki", Scope: "public"},
		}
	})
	for endpoint, want := range map[string][]string{"web": {"203.0.113.5"}, "address": {"2001:db8::5"}, "nowhere": {}} {
		p, err := w.service.CreateDeviceProfile(context.Background(), api.DeviceProfileRequest{DisplayName: "PC", Platform: "windows", Endpoint: endpoint}, admin)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Addresses, want) || p.Addresses == nil || p.Device.Platform != "windows" || p.ContentBase64 != "" || p.Filename != "" {
			t.Errorf("%s: %+v", endpoint, p)
		}
		address := "ADDRESS"
		if len(want) > 0 {
			address = want[0]
		}
		line := "netsh dns add encryption server='" + address + "' dohtemplate='" + strings.ReplaceAll(p.Template, "'", "''") + "' autoupgrade=yes udpfallback=no\n"
		if !strings.Contains(p.Instructions, line) || !strings.Contains(p.Instructions, "/v DoHPolicy /t REG_DWORD /d 3 /f") {
			t.Errorf("instructions %s", p.Instructions)
		}
	}
}

// TestCandidates: never a loopback address, localhost or a name under .local.
func TestCandidates(t *testing.T) {
	addrs := func(s ...string) []netip.Addr {
		var out []netip.Addr
		for _, a := range s {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	w := newWorld(t, func(o *Options) {
		o.Interfaces = func() ([]netip.Addr, error) {
			return addrs("127.0.0.1", "::1", "172.17.0.1", "8.8.4.4", "169.254.1.1", "fe80::1%eth0", "fd00::5", "192.168.1.10"), nil
		}
		o.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "dns.home.example" {
				return addrs("203.0.113.7", "127.0.0.1", "192.168.1.10"), nil
			}
			return nil, errors.New("no such host")
		}
	})
	node := []string{"interface https://172.17.0.1:8443/dns-query", "interface https://[fd00::5]:8443/dns-query", "interface https://192.168.1.10:8443/dns-query"}
	for host, want := range map[string][]string{
		"":                 node,
		"localhost":        node,
		"app.localhost":    node,
		"127.0.0.1":        node,
		"::1":              node,
		"0.0.0.0":          node,
		"fe80::1":          node,
		"kudurru.local":    node,
		"KUDURRU.LOCAL.":   node,
		"local":            node,
		"bad host":         node,
		"192.168.1.10":     {"browser https://192.168.1.10:8443/dns-query", node[0], node[1]},
		"8.8.4.4":          append([]string{"browser https://8.8.4.4:8443/dns-query"}, node...),
		"DNS.home.example": {"browser https://192.168.1.10:8443/dns-query", "browser https://dns.home.example:8443/dns-query", node[0], node[1]},
		"nas":              append([]string{"browser https://nas:8443/dns-query"}, node...),
	} {
		s, err := w.service.DeviceSetup(context.Background(), host)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range s.Candidates {
			got = append(got, c.Source+" "+c.DNS)
			if u, err := url.Parse(c.DNS); err != nil || strings.HasSuffix(u.Hostname(), ".local") {
				t.Errorf("%q offers %s", host, c.DNS)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
	w.configure(func(c *config.Config) { c.Listeners.Devices.Address = "0.0.0.0:9443" })
	if s, _ := w.service.DeviceSetup(context.Background(), "192.168.1.10"); s.Candidates[0].DNS != "https://192.168.1.10:9443/dns-query" {
		t.Errorf("candidates %+v", s.Candidates)
	}
	w.configure(func(c *config.Config) { c.Listeners.Devices.Address = "" })
	if s, _ := w.service.DeviceSetup(context.Background(), "192.168.1.10"); s.Candidates == nil || len(s.Candidates) != 0 {
		t.Errorf("candidates %+v on a node without the listener", s.Candidates)
	}
}

// The address of a container is no suggestion, because no laptop can reach it.
func TestContainerAddresses(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	root := t.TempDir()
	if inContainer(root) {
		t.Error("an empty file system counts as a container")
	}
	for name, link := range map[string]string{"eth0": "7\n", "enp3s0": "2\n"} {
		dir := filepath.Join(root, "net", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "iflink"), []byte(link), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]bool{"eth0": true, "enp3s0": false, "lo": false} {
		if got := containerOnly(filepath.Join(root, "net"), net.Interface{Index: 2, Name: name}); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".dockerenv"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !inContainer(root) {
		t.Error("a container of Docker was not recognized")
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.96.0.1")
	if !inContainer(t.TempDir()) {
		t.Error("a pod was not recognized")
	}
}

func TestDeviceSetup(t *testing.T) {
	w := newWorld(t, func(o *Options) {
		o.Listener = func() api.DeviceListenerState {
			return api.DeviceListenerState{State: "listening", Address: "0.0.0.0:8443"}
		}
	})
	m := w.enrolled("a", devicev1.DeviceTokenSpec{})
	s, err := w.service.DeviceSetup(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled || s.Listener.State != "listening" || len(s.Endpoints) != 2 || s.Endpoints[0].Trust != "auto" || s.Endpoints[0].Addresses == nil || !slices.Equal(s.Pins, []string{specPin}) ||
		len(s.Warnings) != 0 || s.Outside.LastSeen != nil || s.Bundle != "" || s.Instance != specInstance || !s.InstanceSaved || s.Enrollment.InUse != 1 {
		t.Errorf("setup %+v", s)
	}
	m.from = netip.MustParseAddr("8.8.4.4")
	w.wait(time.Minute)
	w.call(request{method: "POST", path: "/status", auth: m.credential, from: m.from, body: strings.Replace(specStatus, `"endpoint":"home"`, `"endpoint":"away"`, 1)})
	w.configure(func(c *config.Config) { c.Devices.Enrollment.Browser = true })
	s, err = w.service.DeviceSetup(context.Background(), "")
	if err != nil || s.Outside.LastSeen == nil || !s.Outside.LastSeen.Equal(specTime.Add(time.Minute)) || s.Outside.Endpoint != "away" {
		t.Errorf("outside %+v, %v", s.Outside, err)
	}
	if b, err := deviceproto.ParseBundle(s.Bundle); err != nil || b.Token != "" || b.Credential != "" || len(b.Endpoints) != 2 {
		t.Errorf("bundle %+v, %v", b, err)
	}
}

// TestTrustAuto is the rule of 7.3 as an agent sees it: in its config and in a link.
func TestTrustAuto(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(c *config.Config)
		trust  deviceproto.Trust
		pins   int
	}{
		"derived certificate": {func(*config.Config) {}, "pin", 1},
		"own certificate": {func(c *config.Config) {
			c.Listeners.Devices.TLS = config.TLSFiles{CertFile: "/c.pem", KeyFile: "/k.pem"}
		}, "webpki", 0},
		"api of another origin": {func(c *config.Config) {
			c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "edge", DNS: "https://dns.example.com/dns-query", API: "https://api.example.com/kudurru-agent/v1", Scope: "public"}}
		}, "webpki", 0},
		"proxy with webpki written": {func(c *config.Config) {
			c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "proxy", DNS: "https://dns.example.com/dns-query", Trust: "webpki", Scope: "public"}}
		}, "webpki", 0},
		"no listener here": {func(c *config.Config) { c.Listeners.Devices.Address = "" }, "webpki", 0},
	} {
		w := newWorld(t)
		w.configure(tc.change)
		var cfg deviceproto.Config
		w.config(w.enrolled("a", devicev1.DeviceTokenSpec{})).want(200, "").into(&cfg)
		made, err := w.service.CreateDeviceToken(context.Background(), api.DeviceTokenRequest{}, admin)
		if err != nil {
			t.Fatal(err)
		}
		b, err := deviceproto.ParseBundle(made.Bundle)
		if err != nil || cfg.Endpoints[0].Trust != tc.trust || b.Endpoints[0].Trust != tc.trust || len(b.Pins) != tc.pins {
			t.Errorf("%s: config %+v, bundle %+v, %v", name, cfg.Endpoints[0], b, err)
		}
	}
}

// TestTagMatchesTheIndex: the tag in the DNS answer of a device comes from the policy
// index, the one in its config from here. If they differed, every agent would fetch its
// config with every query.
func TestTagMatchesTheIndex(t *testing.T) {
	w := newWorld(t)
	w.group("field", &v1alpha1.DeviceSettings{Protected: true, Strict: true, Notice: "x"})
	w.group("default", &v1alpha1.DeviceSettings{FailMode: "closed"})
	var in policy.Input
	for _, group := range []string{"default/default", "default/field", "default/gone"} {
		w.enrolled("laptop", devicev1.DeviceTokenSpec{Group: group})
	}
	for _, o := range w.list(w.serving(), kindGroup).Items {
		in.ClientGroups = append(in.ClientGroups, o.(*v1alpha1.ClientGroup))
	}
	cfg := w.settings()
	in.Devices = policy.DeviceSet{Enabled: true, RecordAddress: true, Devices: w.devices(), Seed: deviceproto.Seed(deviceproto.SeedInput{
		Instance: specInstance, Endpoints: cfg.DeviceEndpoints(), Pins: []string{specPin}, Logging: cfg.DeviceLogging(),
	})}
	index := policy.Build(in, policy.Options{})
	for _, d := range w.devices() {
		identity, ok := index.DeviceByID(d.Name)
		if !ok {
			t.Fatalf("%s is not in the index", d.Name)
		}
		got, err := w.service.config(context.Background(), w, cfg, d, 1, false)
		if err != nil || got.Tag != identity.ConfigTag {
			t.Errorf("group %s: tag %s here and %s in the index, %v", d.Spec.Group, got.Tag, identity.ConfigTag, err)
		}
	}
	if defaultNamespace != policy.DefaultNamespace || defaultGroupName != policy.DefaultGroupName {
		t.Error("the default group is another one than that of the index")
	}
}
