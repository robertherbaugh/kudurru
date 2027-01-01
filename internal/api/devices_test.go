package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	devices "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/rbac"
)

const testDevice = "abcdefghij23"

// stubDevices answers every call with a fixed value and keeps what it was given.
type stubDevices struct {
	calls  []string
	id     string
	filter DeviceFilter
	caller DeviceCaller
	update DeviceUpdate
	batch  DeviceBatch
	host   string
	check  []DeviceEndpointSetting
	next   string
	err    error
}

func (s *stubDevices) called(name string) { s.calls = append(s.calls, name) }

func stubDevice() *DeviceInfo {
	return &DeviceInfo{ID: testDevice, Name: "laptop", DisplayName: "Laptop", Group: "default/default", State: "active", Kind: "agent", Platform: "linux", Credentials: []DeviceCredentialInfo{}, UID: "u1", ResourceVersion: "7"}
}

func (s *stubDevices) ListDevices(_ context.Context, f DeviceFilter) (*DevicePage, error) {
	s.called("ListDevices")
	s.filter = f
	if s.err != nil {
		return nil, s.err
	}
	return &DevicePage{Next: s.next, Enrollment: DeviceSeats{Allowed: true, InUse: 3, Limit: 100}, Partial: true}, nil
}

func (s *stubDevices) GetDevice(_ context.Context, id string) (*DeviceInfo, error) {
	s.called("GetDevice")
	s.id = id
	if s.err != nil {
		return nil, s.err
	}
	return stubDevice(), nil
}

func (s *stubDevices) UpdateDevice(_ context.Context, id string, u DeviceUpdate) (*DeviceInfo, error) {
	s.called("UpdateDevice")
	s.id = id
	s.update = u
	return stubDevice(), s.err
}

func (s *stubDevices) RevokeDevice(_ context.Context, id string) error {
	s.called("RevokeDevice")
	s.id = id
	return s.err
}

func (s *stubDevices) ApproveDevice(_ context.Context, id string, _ DeviceApproval, by DeviceCaller) (*DeviceInfo, error) {
	s.called("ApproveDevice")
	s.id = id
	s.caller = by
	return stubDevice(), s.err
}

func (s *stubDevices) BatchDevices(_ context.Context, b DeviceBatch, by DeviceCaller) (*Processed, error) {
	s.called("BatchDevices")
	s.batch, s.caller = b, by
	return newProcessed(), s.err
}

func (s *stubDevices) RemovalCode(_ context.Context, id string) (string, error) {
	s.called("RemovalCode")
	s.id = id
	return "abcde-fghij", s.err
}

func (s *stubDevices) ListDeviceTokens(context.Context) ([]DeviceTokenInfo, error) {
	s.called("ListDeviceTokens")
	return nil, s.err
}

func (s *stubDevices) CreateDeviceToken(_ context.Context, _ DeviceTokenRequest, by DeviceCaller) (*DeviceTokenCreated, error) {
	s.called("CreateDeviceToken")
	s.caller = by
	return &DeviceTokenCreated{Secret: "kde_x", Warnings: []DeviceWarning{}}, s.err
}

func (s *stubDevices) DeleteDeviceToken(_ context.Context, id string) error {
	s.called("DeleteDeviceToken")
	s.id = id
	return s.err
}

func (s *stubDevices) CreateDeviceProfile(context.Context, DeviceProfileRequest, DeviceCaller) (*DeviceProfile, error) {
	s.called("CreateDeviceProfile")
	return &DeviceProfile{Device: *stubDevice(), Addresses: []string{}}, s.err
}

func (s *stubDevices) DeviceSetup(_ context.Context, host string) (*DeviceSetup, error) {
	s.called("DeviceSetup")
	s.host = host
	return &DeviceSetup{Listener: DeviceListenerState{State: DeviceListenerOff}, Endpoints: []DeviceEndpointSetting{}, Candidates: []DeviceCandidate{}, Pins: []string{}, Warnings: []DeviceWarning{}}, s.err
}

func (s *stubDevices) CheckDeviceSetup(_ context.Context, e []DeviceEndpointSetting) ([]DeviceCheckResult, error) {
	s.called("CheckDeviceSetup")
	s.check = e
	return nil, s.err
}

func (s *stubDevices) ListOwnDevices(_ context.Context, by DeviceCaller) ([]DeviceInfo, error) {
	s.called("ListOwnDevices")
	s.caller = by
	return nil, s.err
}

func (s *stubDevices) RemoveOwnDevice(_ context.Context, id string, by DeviceCaller) error {
	s.called("RemoveOwnDevice")
	s.id = id
	s.caller = by
	return s.err
}

func (s *stubDevices) LookupDeviceActivation(context.Context, string, DeviceCaller) (*DeviceActivation, error) {
	s.called("LookupDeviceActivation")
	return &DeviceActivation{Platform: "linux"}, s.err
}

func (s *stubDevices) ActivateDevice(_ context.Context, _ string, by DeviceCaller) (*DeviceInfo, error) {
	s.called("ActivateDevice")
	s.caller = by
	return stubDevice(), s.err
}

// deviceRoute is one line of the table in dev-docs/device-agent.md 8.1. allowed and
// denied are users of the test bindings.
type deviceRoute struct {
	method, path    string
	allowed, denied string
	body            any
	status          int
	call            string
	class           FollowerClass // empty for a read
	static          bool          // refused with file-managed nodes
}

var deviceRoutes = []deviceRoute{
	{"GET", "/devices", "auditor", "viewer", nil, 200, "ListDevices", "", false},
	{"GET", "/devices/" + testDevice, "auditor", "viewer", nil, 200, "GetDevice", "", false},
	{"PATCH", "/devices/" + testDevice, "operator", "auditor", map[string]any{"uid": "u1", "resourceVersion": "7", "state": "disabled"}, 200, "UpdateDevice", FollowerPrimary, true},
	{"DELETE", "/devices/" + testDevice, "operator", "auditor", nil, 204, "RevokeDevice", FollowerPrimary, true},
	{"POST", "/devices/" + testDevice + "/approve", "operator", "auditor", map[string]any{"uid": "u1"}, 200, "ApproveDevice", FollowerPrimary, true},
	{"GET", "/devices/" + testDevice + "/removal-code", "operator", "auditor", nil, 200, "RemovalCode", "", false},
	{"POST", "/devices/batch", "operator", "auditor", map[string]any{"action": "disable", "items": []any{map[string]any{"id": testDevice, "uid": "u1"}}}, 200, "BatchDevices", FollowerPrimary, true},
	{"GET", "/devices/tokens", "auditor", "viewer", nil, 200, "ListDeviceTokens", "", false},
	{"POST", "/devices/tokens", "operator", "auditor", map[string]any{}, 201, "CreateDeviceToken", FollowerPrimary, true},
	{"DELETE", "/devices/tokens/" + testDevice, "operator", "auditor", nil, 204, "DeleteDeviceToken", FollowerPrimary, true},
	{"POST", "/devices/profiles", "operator", "auditor", map[string]any{"displayName": "Phone", "platform": "apple", "endpoint": "away"}, 201, "CreateDeviceProfile", FollowerPrimary, true},
	{"GET", "/devices/setup", "auditor", "viewer", nil, 200, "DeviceSetup", "", false},
	{"POST", "/devices/setup/check", "admin", "auditor", map[string]any{}, 200, "CheckDeviceSetup", FollowerLocal, false},
	{"GET", "/devices/own", "viewer", "nobody", nil, 200, "ListOwnDevices", "", false},
	{"DELETE", "/devices/own/" + testDevice, "viewer", "nobody", nil, 204, "RemoveOwnDevice", FollowerPrimary, true},
	{"POST", "/devices/activation/lookup", "viewer", "nobody", map[string]any{"code": "7QKM-2XPA"}, 200, "LookupDeviceActivation", FollowerLocal, false},
	{"POST", "/devices/activation", "viewer", "nobody", map[string]any{"code": "7QKM-2XPA"}, 200, "ActivateDevice", FollowerPrimary, true},
}

func TestDeviceRoutes(t *testing.T) {
	stub := &stubDevices{}
	h := newHarness(t, func(o *Options) { o.Devices = stub })
	plain := newHarness(t)
	static := newHarness(t, func(o *Options) {
		o.Devices = &stubDevices{}
		o.Config.Cluster.Role = "static"
	})
	follower := newHarness(t, func(o *Options) { o.Devices, o.ClusterRole = &stubDevices{}, followerRole })
	for _, r := range deviceRoutes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			path := BasePath + r.path
			h.do(r.method, path, "", r.body).want(http.StatusUnauthorized)
			h.do(r.method, path, r.denied, r.body).want(http.StatusForbidden)
			stub.calls, stub.id = nil, ""
			h.do(r.method, path, r.allowed, r.body).want(r.status)
			if !slices.Equal(stub.calls, []string{r.call}) {
				t.Errorf("calls %v, want %s", stub.calls, r.call)
			}
			if strings.Contains(path, testDevice) {
				if stub.id != testDevice {
					t.Errorf("ID %q", stub.id)
				}
				h.do(r.method, strings.Replace(path, testDevice, "BAD", 1), r.allowed, r.body).want(http.StatusBadRequest)
			}

			// Without an implementation: 403 before 501, and 501 before the syntax of
			// the parameters and the body.
			plain.do(r.method, path, r.denied, r.body).want(http.StatusForbidden)
			if got := plain.do(r.method, path, r.allowed, r.body).want(http.StatusNotImplemented).errKey(); got != KeyNotImplemented {
				t.Errorf("without devices the key is %q", got)
			}
			plain.do(r.method, strings.ReplaceAll(path, testDevice, "BAD"), r.allowed, map[string]any{"unknown": true}).want(http.StatusNotImplemented)

			fixed := static.do(r.method, path, r.allowed, r.body)
			if (fixed.Code == http.StatusServiceUnavailable && fixed.errKey() == KeyReadOnly) != r.static {
				t.Errorf("file-managed nodes: %d %s", fixed.Code, fixed.Body.String())
			}
			there := follower.do(r.method, path, r.allowed, r.body)
			if (there.errKey() == KeyPrimaryRequired) != (r.class == FollowerPrimary) {
				t.Errorf("on a follower: %d %s", there.Code, there.Body.String())
			}
			if op := deviceOperation(t, h, r); r.class != "" && OperationFollowerClass(op) != r.class {
				t.Errorf("%s has the follower class %s", op, OperationFollowerClass(op))
			}
		})
	}
	n := 0
	for path, item := range h.srv.OpenAPI().Paths {
		if !strings.HasPrefix(path, "/devices") {
			continue
		}
		for _, op := range []any{item.Get, item.Put, item.Post, item.Patch, item.Delete} {
			if !reflect.ValueOf(op).IsNil() {
				n++
			}
		}
	}
	if n != len(deviceRoutes) {
		t.Errorf("%d device operations are registered, this table has %d", n, len(deviceRoutes))
	}
}

// deviceOperation is the operation ID of a route.
func deviceOperation(t *testing.T, h *harness, r deviceRoute) string {
	t.Helper()
	path := r.path
	for _, prefix := range []string{"/devices/tokens/", "/devices/own/", "/devices/"} {
		if rest, ok := strings.CutPrefix(path, prefix+testDevice); ok {
			path = prefix + "{id}" + rest
		}
	}
	item := h.srv.OpenAPI().Paths[path]
	if item == nil {
		t.Fatalf("no route %s", path)
	}
	for method, op := range map[string]any{"GET": item.Get, "POST": item.Post, "PATCH": item.Patch, "DELETE": item.Delete} {
		if v := reflect.ValueOf(op); method == r.method && !v.IsNil() {
			return v.Elem().FieldByName("OperationID").String()
		}
	}
	t.Fatalf("no operation %s %s", r.method, path)
	return ""
}

// TestOwnDevicesAtAnyScope: devices.own counts at any scope, because a zone-admin
// holds it at its zones only. No other device permission does.
func TestOwnDevicesAtAnyScope(t *testing.T) {
	stub := &stubDevices{}
	roles := []string{"zone-admin@zone:home"}
	h := newHarness(t, func(o *Options) {
		o.Devices = stub
		o.Roles = func(context.Context, auth.Principal) []string { return roles }
		o.Authorizer = scopedAuthorizer{user: "zoneadmin", scope: rbac.Scope{Kind: rbac.ScopeZone, Name: "home"}}
	})
	for _, r := range deviceRoutes {
		if strings.Contains(r.path, "/own") || strings.Contains(r.path, "/activation") {
			h.do(r.method, BasePath+r.path, "zoneadmin", r.body).want(r.status)
			h.do(r.method, BasePath+r.path, "viewer", r.body).want(http.StatusForbidden)
		} else {
			h.do(r.method, BasePath+r.path, "zoneadmin", r.body).want(http.StatusForbidden)
		}
	}
	if stub.caller.Name != "zoneadmin" || stub.caller.Approver {
		t.Errorf("caller %+v", stub.caller)
	}
	// A reported grant is only a scope to ask for: the authorizer decides.
	roles = []string{"zone-admin@zone:other", "not a grant@", "viewer"}
	var refused Error
	h.do("GET", BasePath+"/devices/own", "zoneadmin", nil).want(http.StatusForbidden).json(&refused)
	if m := refused.Body.Missing; m == nil || *m != (Missing{Resource: "devices", Verb: "own", Scope: "cluster"}) {
		t.Errorf("missing %+v", m)
	}
}

// scopedAuthorizer allows one user everything at one scope and nothing elsewhere.
type scopedAuthorizer struct {
	user  string
	scope rbac.Scope
}

func (a scopedAuthorizer) Authorize(_ context.Context, p rbac.Principal, at rbac.Attributes) (rbac.Decision, error) {
	return rbac.Decision{Allowed: p.Name == a.user && at.Scope == a.scope, Path: "binding", Missing: &at}, nil
}

func TestDeviceRequests(t *testing.T) {
	stub := &stubDevices{next: "laptop"}
	h := newHarness(t, func(o *Options) { o.Devices = stub })
	base := BasePath + "/devices"

	list := h.do("GET", base+"?state=active&group=default/kids&q=Lap&limit=5", "auditor", nil).want(http.StatusOK).m()
	if stub.filter != (DeviceFilter{State: "active", Group: "default/kids", Query: "Lap", Limit: 5}) {
		t.Errorf("filter %+v", stub.filter)
	}
	if list["partial"] != true || len(list["items"].([]any)) != 0 || len(list["nodes"].([]any)) != 0 {
		t.Errorf("list %v", list)
	}
	h.do("GET", base+"?continue="+list["continue"].(string), "auditor", nil).want(http.StatusOK)
	if stub.filter != (DeviceFilter{Limit: DefaultDevicePage, After: "laptop"}) {
		t.Errorf("filter of the second page %+v", stub.filter)
	}
	h.do("GET", base+"?continue=%21%21", "auditor", nil).want(http.StatusBadRequest)

	// The status of a device that no node has seen is null, not absent.
	one := h.do("GET", base+"/"+testDevice, "auditor", nil).want(http.StatusOK).m()
	if v, ok := one["status"]; !ok || v != nil {
		t.Errorf("status is %v, present %v", v, ok)
	}

	// Absent, empty and set fields of a change are three different things.
	h.do("PATCH", base+"/"+testDevice, "operator", map[string]any{"uid": "u1", "resourceVersion": "7", "owner": ""}).want(http.StatusOK)
	if stub.update.Owner == nil || *stub.update.Owner != "" || stub.update.Name != nil || stub.update.State != nil {
		t.Errorf("update %+v", stub.update)
	}

	r := h.req("GET", base+"/setup", "auditor", nil)
	r.Host = "[2001:db8::1]:8443"
	h.serve(r).want(http.StatusOK)
	if stub.host != "2001:db8::1" {
		t.Errorf("host %q", stub.host)
	}

	// No body checks what is saved.
	if out := h.do("POST", base+"/setup/check", "admin", nil).want(http.StatusOK).m(); out["results"] == nil || stub.check != nil {
		t.Errorf("results %v, checked %v", out["results"], stub.check)
	}
	h.do("POST", base+"/setup/check", "admin", map[string]any{"endpoints": []any{map[string]any{"id": "home", "dns": "https://192.0.2.1:8443/dns-query", "scope": "lan"}}}).want(http.StatusOK)
	if len(stub.check) != 1 || stub.check[0].ID != "home" {
		t.Errorf("checked %+v", stub.check)
	}

	h.do("GET", base+"/own", "viewer", nil).want(http.StatusOK)
	if stub.caller.Name != "viewer" || stub.caller.Key == "" || stub.caller.Approver {
		t.Errorf("caller %+v", stub.caller)
	}
	h.do("POST", base+"/activation", "operator", map[string]any{"code": "7qkm2xpa"}).want(http.StatusOK)
	if stub.caller.Name != "operator" || !stub.caller.Approver {
		t.Errorf("caller %+v", stub.caller)
	}
}

func TestDeviceBatchChecksItsAction(t *testing.T) {
	stub := &stubDevices{}
	h := newHarness(t, func(o *Options) {
		o.Devices = stub
		o.Authorizer = deviceVerbs{"writer": {"write"}, "approver": {"write", "approve"}, "remover": {"write", "delete"}}
	})
	for _, tc := range []struct {
		user, action, group string
		status              int
	}{
		{"writer", "disable", "", 200},
		{"writer", "enable", "", 200},
		{"writer", "move", "default/kids", 200},
		{"writer", "move", "", 400},
		{"writer", "disable", "default/kids", 400},
		{"writer", "approve", "", 403},
		{"writer", "revoke", "", 403},
		{"approver", "approve", "", 200},
		{"approver", "approve", "default/kids", 200},
		{"approver", "revoke", "", 403},
		{"remover", "revoke", "", 200},
		{"remover", "approve", "", 403},
		{"writer", "explode", "", 400},
	} {
		body := map[string]any{"action": tc.action, "items": []any{map[string]any{"id": testDevice, "uid": "u1"}}}
		if tc.group != "" {
			body["group"] = tc.group
		}
		stub.calls = nil
		r := h.do("POST", BasePath+"/devices/batch", tc.user, body)
		if r.Code != tc.status || (len(stub.calls) == 1) != (tc.status == 200) {
			t.Errorf("%s %s: %d (%v) %s", tc.user, tc.action, r.Code, stub.calls, r.Body.String())
		}
	}
	many := make([]any, MaxDeviceBatch+1)
	for i := range many {
		many[i] = map[string]any{"id": testDevice, "uid": "u" + strconv.Itoa(i)}
	}
	h.do("POST", BasePath+"/devices/batch", "writer", map[string]any{"action": "disable", "items": many}).want(http.StatusBadRequest)
	h.do("POST", BasePath+"/devices/batch", "writer", map[string]any{"action": "disable", "items": many[1:]}).want(http.StatusOK)
}

// deviceVerbs grants verbs on devices by user name.
type deviceVerbs map[string][]string

func (v deviceVerbs) Authorize(_ context.Context, p rbac.Principal, a rbac.Attributes) (rbac.Decision, error) {
	return rbac.Decision{Allowed: a.Resource == "devices" && slices.Contains(v[p.Name], a.Verb), Path: rbac.PathNone, Missing: &a}, nil
}

func TestRemovalCodeIsAudited(t *testing.T) {
	stub := &stubDevices{}
	h := newHarness(t, func(o *Options) { o.Devices = stub })
	path := BasePath + "/devices/" + testDevice + "/removal-code"
	if got := h.do("GET", path, "operator", nil).want(http.StatusOK).m()["code"]; got != "abcde-fghij" {
		t.Errorf("code %v", got)
	}
	stub.err = errNotFound("device " + testDevice)
	h.do("GET", path, "operator", nil).want(http.StatusNotFound)
	var results []string
	for _, e := range h.audit.Events() {
		if e.Action != "device.removal-code" {
			continue
		}
		results = append(results, e.Result)
		if e.Resource.Name != testDevice || e.Actor.Name != "operator" || strings.Contains(string(e.After), "abcde") {
			t.Errorf("event %+v", e)
		}
	}
	if !slices.Equal(results, []string{audit.ResultSuccess, audit.ResultError}) {
		t.Errorf("results %v", results)
	}
}

func TestDeviceErrorsPassThrough(t *testing.T) {
	stub := &stubDevices{err: newError(http.StatusConflict, KeyConflict, "the device changed", "")}
	h := newHarness(t, func(o *Options) { o.Devices = stub })
	if got := h.do("GET", BasePath+"/devices/"+testDevice, "auditor", nil).want(http.StatusConflict).errKey(); got != KeyConflict {
		t.Errorf("key %q", got)
	}
	stub.err = DeviceError(http.StatusTooManyRequests, KeyRateLimited, "too many tries", "", 1500*time.Millisecond)
	if r := h.do("POST", BasePath+"/devices/activation", "viewer", map[string]any{"code": "7QKM-2XPA"}).want(http.StatusTooManyRequests); r.Header().Get("Retry-After") != "2" || r.errKey() != KeyRateLimited {
		t.Errorf("Retry-After %q: %s", r.Header().Get("Retry-After"), r.Body.String())
	}
	stub.err = errors.New("not one of the documented errors")
	if got := h.do("GET", BasePath+"/devices", "auditor", nil).want(http.StatusInternalServerError).errKey(); got != KeyInternal {
		t.Errorf("key %q", got)
	}
}

// The tags repeat values that other packages own.
func TestDeviceTags(t *testing.T) {
	join := func(v ...string) string { return strings.Join(v, ",") }
	platforms := join(devices.PlatformMacOS, devices.PlatformWindows, devices.PlatformLinux, devices.PlatformOther)
	idPattern := deviceIDPattern
	for _, tc := range []struct {
		of         any
		field, tag string
		want       string
	}{
		{DeviceInfo{}, "State", "enum", join(string(devices.StateActive), string(devices.StatePending), string(devices.StateDisabled))},
		{DeviceInfo{}, "Kind", "enum", join(devices.DeviceKindAgent, devices.DeviceKindProfile)},
		{DeviceInfo{}, "Platform", "enum", platforms},
		{DeviceActivation{}, "Platform", "enum", platforms},
		{DeviceCredentialInfo{}, "Form", "enum", join(devices.FormHeader, devices.FormPath)},
		{deviceListInput{}, "State", "enum", join(string(devices.StateActive), string(devices.StatePending), string(devices.StateDisabled))},
		{deviceListInput{}, "Limit", "maximum", strconv.Itoa(MaxDevicePage)},
		{deviceListInput{}, "Limit", "default", strconv.Itoa(DefaultDevicePage)},
		{DeviceUpdate{}, "State", "enum", join(string(devices.StateActive), string(devices.StateDisabled))},
		{DeviceUpdate{}, "DisplayName", "maxLength", strconv.Itoa(devices.MaxDisplayName)},
		{DeviceUpdate{}, "Owner", "maxLength", strconv.Itoa(devices.MaxOwner)},
		{DeviceApproval{}, "Owner", "maxLength", strconv.Itoa(devices.MaxOwner)},
		{DeviceBatch{}, "Action", "enum", join(DeviceBatchApprove, DeviceBatchDisable, DeviceBatchEnable, DeviceBatchRevoke, DeviceBatchMove)},
		{DeviceBatch{}, "Items", "maxItems", strconv.Itoa(MaxDeviceBatch)},
		{DeviceTokenRequest{}, "Description", "maxLength", strconv.Itoa(devices.MaxDescription)},
		{DeviceTokenRequest{}, "MaxUses", "maximum", strconv.Itoa(devices.MaxTokenUses)},
		{DeviceTokenRequest{}, "Owner", "maxLength", strconv.Itoa(devices.MaxOwner)},
		{DeviceProfileRequest{}, "DisplayName", "maxLength", strconv.Itoa(devices.MaxDisplayName)},
		{DeviceEndpointSetting{}, "DNS", "maxLength", strconv.Itoa(deviceproto.MaxURL)},
		{DeviceEndpointSetting{}, "Addresses", "maxItems", strconv.Itoa(deviceproto.MaxEndpointAddress)},
		{DeviceEndpointSetting{}, "Scope", "enum", join(string(deviceproto.ScopeLAN), string(deviceproto.ScopePublic))},
		{DeviceEndpointSetting{}, "Trust", "enum", join("auto", string(deviceproto.TrustPin), string(deviceproto.TrustWebPKI))},
		{DeviceCheckRequest{}, "Endpoints", "maxItems", strconv.Itoa(deviceproto.MaxEndpoints)},
		{DeviceListenerState{}, "State", "enum", join(DeviceListenerOff, DeviceListenerListening, DeviceListenerFailed)},
		{DeviceCheckResult{}, "Result", "enum", join(DeviceCheckOK, DeviceCheckWrongServer, DeviceCheckBadCertificate, DeviceCheckUnreachable)},
		{deviceIDInput{}, "ID", "pattern", idPattern},
		{deviceUpdateInput{}, "ID", "pattern", idPattern},
		{deviceApproveInput{}, "ID", "pattern", idPattern},
		{DeviceBatchItem{}, "ID", "pattern", idPattern},
		{DeviceTokenRequest{}, "Device", "pattern", idPattern},
		{DNSQueryRequest{}, "Device", "pattern", idPattern},
	} {
		f, ok := reflect.TypeOf(tc.of).FieldByName(tc.field)
		if !ok || f.Tag.Get(tc.tag) != tc.want {
			t.Errorf("%T.%s has %s %q, want %q", tc.of, tc.field, tc.tag, f.Tag.Get(tc.tag), tc.want)
		}
	}
	if devicecred.IDLen != 12 || !devicecred.ValidID(testDevice) {
		t.Errorf("an ID has %d characters; change deviceIDPattern", devicecred.IDLen)
	}
}

func TestAgentHandlerIsOutsideTheAPI(t *testing.T) {
	path := deviceproto.BasePath + deviceproto.PathHello
	h := newHarness(t)
	for _, p := range []string{path, deviceproto.BasePath + "/", deviceproto.BasePath + "/anything"} {
		if r := h.do("GET", p, "", nil).want(http.StatusNotFound); r.Body.Len() != 0 {
			t.Errorf("GET %s without a handler has a body: %s", p, r.Body.String())
		}
	}
	var got []string
	h = newHarness(t, func(o *Options) {
		// A follower over its node limit still serves its agents.
		o.License, o.Membership = licenseManager(t, 0), peers(5)
		o.ClusterRole = followerRole
		o.AgentHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Method+" "+r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		})
	})
	h.do("GET", path, "", nil).want(http.StatusTeapot)
	h.do("POST", deviceproto.BasePath+deviceproto.PathEnroll, "", map[string]any{}).want(http.StatusTeapot)
	if !slices.Equal(got, []string{"GET " + path, "POST " + deviceproto.BasePath + "/enroll"}) {
		t.Errorf("requests %v", got)
	}
}

func TestQueryAsDevice(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Chain = pipeline.MustNew(answerStage{}) })
	body := map[string]any{"name": "example.com", "device": testDevice}
	h.do("POST", BasePath+"/dns/query", "viewer", body).want(http.StatusForbidden)
	h.do("POST", BasePath+"/dns/query", "operator", body).want(http.StatusNotImplemented)
	h.do("POST", BasePath+"/dns/query", "operator", map[string]any{"name": "example.com", "device": "BAD"}).want(http.StatusBadRequest)

	identity := &pipeline.DeviceIdentity{ID: testDevice, Name: "laptop", LogName: "device:laptop"}
	var asked *pipeline.Request
	h = newHarness(t, func(o *Options) {
		o.Chain = pipeline.MustNew(stageFunc(func(req *pipeline.Request) (*pipeline.Response, error) {
			asked = req
			return answerStage{}.Serve(req, nil)
		}))
		o.DeviceIdentity = func(req *pipeline.Request, id string) (*pipeline.DeviceIdentity, bool) {
			return identity, req != nil && id == testDevice
		}
	})
	h.do("POST", BasePath+"/dns/query", "viewer", body).want(http.StatusForbidden)
	h.do("POST", BasePath+"/dns/query", "operator", map[string]any{"name": "example.com", "device": "aaaaaaaaaaaa"}).want(http.StatusNotFound)
	if asked != nil {
		t.Fatal("a query was asked as a device that may not query")
	}
	h.do("POST", BasePath+"/dns/query", "operator", body).want(http.StatusOK)
	d := asked.Client.Device
	if !d.Verified() || d.Identity != identity || !d.Charged || !asked.Client.Synthetic {
		t.Errorf("asked with %+v, synthetic %t", d, asked.Client.Synthetic)
	}
	// Without a device nothing of this is there.
	h.do("POST", BasePath+"/dns/query", "viewer", map[string]any{"name": "example.com"}).want(http.StatusOK)
	if asked.Client.Device != nil {
		t.Error("an ordinary query has a device")
	}
}

// stageFunc is a stage that answers every query.
type stageFunc func(*pipeline.Request) (*pipeline.Response, error)

func (stageFunc) Name() string { return answerStage{}.Name() }

func (f stageFunc) Serve(req *pipeline.Request, _ pipeline.Next) (*pipeline.Response, error) {
	return f(req)
}

// TestUpdateMessage: both forms of GET /info/messages report a newer release.
func TestUpdateMessage(t *testing.T) {
	for name, captured := range map[string]bool{"live": false, "captured": true} {
		t.Run(name, func(t *testing.T) {
			available := true
			h := newHarness(t, func(o *Options) {
				o.Version.Version = "v0.2.0"
				o.UpdateAvailable = func() (string, bool) { return "v0.3.0", available }
				if captured {
					o.InfoMessageReads = infoReadFunc(func(context.Context, time.Time, func(string, string, string, string, string, string) error) error {
						return nil
					})
				}
			})
			find := func() (DiagnosisMessage, bool) {
				var out List[DiagnosisMessage]
				h.do(http.MethodGet, "/api/v1/info/messages", "viewer", nil).want(http.StatusOK).json(&out)
				i := slices.IndexFunc(out.Items, func(m DiagnosisMessage) bool { return m.Reason == "UpdateAvailable" })
				if i < 0 {
					return DiagnosisMessage{}, false
				}
				return out.Items[i], true
			}
			m, ok := find()
			if !ok || m.Severity != "info" || m.Object != "Release/v0.3.0" || m.Message != "kudurru v0.3.0 is available; this node runs v0.2.0" || m.Node == "" {
				t.Fatalf("%v %+v", ok, m)
			}
			available = false
			if m, ok := find(); ok {
				t.Fatalf("up to date, still %+v", m)
			}
		})
	}
}

// TestDeviceMessages: both forms of GET /info/messages show what the node says about its
// devices.
func TestDeviceMessages(t *testing.T) {
	message := DiagnosisMessage{Severity: "error", Source: "devices", Reason: "DevicesListenerFailed", Message: "The devices listener is not running", Hint: "another port"}
	for name, captured := range map[string]bool{"live": false, "captured": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(o *Options) {
				o.DeviceMessages = func(context.Context) []DiagnosisMessage { return []DiagnosisMessage{message} }
				if captured {
					o.InfoMessageReads = infoReadFunc(func(context.Context, time.Time, func(string, string, string, string, string, string) error) error {
						return nil
					})
				}
			})
			var out List[DiagnosisMessage]
			h.do(http.MethodGet, "/api/v1/info/messages", "viewer", nil).want(http.StatusOK).json(&out)
			i := slices.IndexFunc(out.Items, func(m DiagnosisMessage) bool { return m.Reason == message.Reason })
			if i < 0 || out.Items[i].Message != message.Message || out.Items[i].Hint != message.Hint || out.Items[i].Node == "" {
				t.Fatalf("%+v", out.Items)
			}
		})
	}
}
