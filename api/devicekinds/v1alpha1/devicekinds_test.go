package v1alpha1

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const testPin = "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="

var testNow = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

func testDevice() *Device {
	expires, approved := metav1.NewTime(testNow.Add(24*time.Hour)), metav1.NewTime(testNow)
	return &Device{
		ObjectMeta: metav1.ObjectMeta{Name: "k7q2mfa5xw3c", Labels: map[string]string{"a": "b"}},
		Spec: DeviceSpec{
			Name: "danas-laptop", DisplayName: "Danas Laptop", Owner: "dana", Group: "default/default",
			State: StateActive, Kind: DeviceKindAgent, Platform: PlatformWindows, MachineHash: strings.Repeat("ab", 32),
			Credentials: []DeviceCredential{
				{ID: "k7q2mfa5xw3c", Form: FormHeader, SHA256: strings.Repeat("0d", 32), CreatedAt: metav1.NewTime(testNow), ExpiresAt: &expires},
				{ID: "r5dy7gsu4mqe", Form: FormHeader, SHA256: strings.Repeat("0e", 32), CreatedAt: metav1.NewTime(testNow)},
			},
			EnrolledAt: metav1.NewTime(testNow), EnrolledVia: ViaTokenPrefix + "t4m6zqp2hd7n", ApprovedBy: "admin", ApprovedAt: &approved,
		},
	}
}

func testToken() *DeviceToken {
	expires := metav1.NewTime(testNow.Add(time.Hour))
	return &DeviceToken{
		ObjectMeta: metav1.ObjectMeta{Name: "t4m6zqp2hd7n"},
		Spec: DeviceTokenSpec{
			SHA256: strings.Repeat("0f", 32), Description: "Dana", Group: "default/default", Owner: "dana", CreatedBy: "admin",
			MaxUses: 1, LastDevice: "k7q2mfa5xw3c", ExpiresAt: &expires, ReplaceSameMachine: true,
		},
	}
}

func TestDeviceValidate(t *testing.T) {
	if err := testDevice().Validate(); err != nil {
		t.Fatal(err)
	}
	pending := testDevice()
	pending.Spec.State, pending.Spec.EnrolledVia = StatePending, ViaBrowser
	pending.Spec.Activation = &DeviceActivation{CodeSHA256: deviceproto.ActivationDigest("7QKM2XPA"), ExpiresAt: metav1.NewTime(testNow.Add(10 * time.Minute))}
	if err := pending.Validate(); err != nil {
		t.Fatal(err)
	}
	profile := testDevice()
	profile.Spec.Kind, profile.Spec.EnrolledVia, profile.Spec.Credentials = DeviceKindProfile, ViaProfile, profile.Spec.Credentials[:1]
	profile.Spec.Credentials[0].Form = FormPath
	if err := profile.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Device){
		"namespace":            func(d *Device) { d.Namespace = "default" },
		"object name":          func(d *Device) { d.Name = "danas-laptop" },
		"name":                 func(d *Device) { d.Spec.Name = "Danas Laptop" },
		"long name":            func(d *Device) { d.Spec.Name = strings.Repeat("a", 41) },
		"hyphen at the end":    func(d *Device) { d.Spec.Name = "a-" },
		"display name":         func(d *Device) { d.Spec.DisplayName = "a\nb" },
		"long display name":    func(d *Device) { d.Spec.DisplayName = strings.Repeat("a", 129) },
		"owner":                func(d *Device) { d.Spec.Owner = strings.Repeat("a", 257) },
		"no group":             func(d *Device) { d.Spec.Group = "" },
		"group":                func(d *Device) { d.Spec.Group = "default" },
		"group with two names": func(d *Device) { d.Spec.Group = "a/b/c" },
		"state":                func(d *Device) { d.Spec.State = "revoked" },
		"kind":                 func(d *Device) { d.Spec.Kind = "router" },
		"platform":             func(d *Device) { d.Spec.Platform = "beos" },
		"machine":              func(d *Device) { d.Spec.MachineHash = "ab" },
		"no credential":        func(d *Device) { d.Spec.Credentials = nil },
		"five credentials":     func(d *Device) { d.Spec.Credentials = make([]DeviceCredential, 5) },
		"repeated credential":  func(d *Device) { d.Spec.Credentials[1].ID = d.Spec.Credentials[0].ID },
		"form of a profile":    func(d *Device) { d.Spec.Credentials[0].Form = FormPath },
		"digest in upper case": func(d *Device) { d.Spec.Credentials[0].SHA256 = strings.Repeat("0D", 32) },
		"via":                  func(d *Device) { d.Spec.EnrolledVia = "token:x" },
		"activation, active":   func(d *Device) { d.Spec.Activation = pending.Spec.Activation },
	} {
		t.Run(name, func(t *testing.T) {
			d := testDevice()
			change(d)
			err := d.Validate()
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), "ana") {
				t.Fatalf("the error %q quotes a value", err)
			}
		})
	}
	if (*Device)(nil).Validate() == nil || (*DeviceToken)(nil).Validate() == nil {
		t.Fatal("nil is valid")
	}
}

func TestTokenValidate(t *testing.T) {
	if err := testToken().Validate(); err != nil {
		t.Fatal(err)
	}
	again := &DeviceToken{ObjectMeta: metav1.ObjectMeta{Name: "t4m6zqp2hd7n"}, Spec: DeviceTokenSpec{SHA256: strings.Repeat("0f", 32), MaxUses: 1, Device: "k7q2mfa5xw3c"}}
	if err := again.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*DeviceToken){
		"object name":      func(d *DeviceToken) { d.Name = "x" },
		"digest":           func(d *DeviceToken) { d.Spec.SHA256 = "" },
		"no group":         func(d *DeviceToken) { d.Spec.Group = "" },
		"negative uses":    func(d *DeviceToken) { d.Spec.Uses = -1 },
		"too many uses":    func(d *DeviceToken) { d.Spec.Uses = 2 },
		"negative limit":   func(d *DeviceToken) { d.Spec.MaxUses = -1 },
		"last device":      func(d *DeviceToken) { d.Spec.LastDevice = "x" },
		"device and group": func(d *DeviceToken) { d.Spec.Device = "k7q2mfa5xw3c" },
		"description":      func(d *DeviceToken) { d.Spec.Description = "\x1b[31m" },
	} {
		t.Run(name, func(t *testing.T) {
			d := testToken()
			change(d)
			if err := d.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestCountsAndTimes(t *testing.T) {
	for state, want := range map[DeviceState]bool{StateActive: true, StateDisabled: true, StatePending: false, "": false} {
		for _, kind := range []string{DeviceKindAgent, DeviceKindProfile} {
			d := testDevice()
			d.Spec.State, d.Spec.Kind = state, kind
			if d.Counts() != want {
				t.Errorf("%s %s counts: %v", state, kind, !want)
			}
		}
	}
	if (*Device)(nil).Counts() {
		t.Error("nil counts")
	}
	d := testDevice()
	d.Spec.State, d.Spec.Activation = StatePending, &DeviceActivation{ExpiresAt: metav1.NewTime(testNow)}
	if !d.Lapsed(testNow) || d.Lapsed(testNow.Add(-time.Second)) {
		t.Error("lapse of a browser enrollment")
	}
	d.Spec.Activation = nil
	if d.Lapsed(testNow) {
		t.Error("a device that waits for approval lapsed")
	}
	tok := testToken()
	if tok.Expired(testNow) || !tok.Expired(testNow.Add(time.Hour)) || tok.Used() {
		t.Error("token")
	}
	tok.Spec.Uses, tok.Spec.ExpiresAt = 1, nil
	if !tok.Used() || tok.Expired(testNow.AddDate(100, 0, 0)) {
		t.Error("used token without expiry")
	}
	tok.Spec.MaxUses = 0
	if tok.Used() {
		t.Error("a token without a limit is used up")
	}
}

func TestDeepCopyDetaches(t *testing.T) {
	d := testDevice()
	d.Spec.Activation = &DeviceActivation{CodeSHA256: "x", ExpiresAt: metav1.NewTime(testNow)}
	c := d.DeepCopyObject().(*Device)
	if !reflect.DeepEqual(c, d) {
		t.Fatal("the copy differs")
	}
	c.Labels["a"], c.Spec.Credentials[0].SHA256, c.Spec.Activation.CodeSHA256 = "c", "", ""
	c.Spec.Credentials[0].ExpiresAt.Time, c.Spec.ApprovedAt.Time = time.Time{}, time.Time{}
	fresh := testDevice()
	fresh.Spec.Activation = &DeviceActivation{CodeSHA256: "x", ExpiresAt: metav1.NewTime(testNow)}
	if !reflect.DeepEqual(d, fresh) {
		t.Fatal("a change of the copy reached the original")
	}
	list := &DeviceList{Items: []Device{*testDevice()}}
	copied := list.DeepCopyObject().(*DeviceList)
	copied.Items[0].Spec.Credentials[0].ID = ""
	if list.Items[0].Spec.Credentials[0].ID == "" {
		t.Fatal("the list shares its items")
	}
	tok := testToken()
	tc := tok.DeepCopyObject().(*DeviceToken)
	tc.Spec.ExpiresAt.Time = time.Time{}
	if !reflect.DeepEqual(tok, testToken()) {
		t.Fatal("the token shares its expiry")
	}
	tokens := (&DeviceTokenList{Items: []DeviceToken{*tok}}).DeepCopyObject().(*DeviceTokenList)
	if !reflect.DeepEqual(tokens.Items[0], *tok) {
		t.Fatal("the token list differs")
	}
}

// Every field that must never reach the audit trail holds a marker; the documents
// must not.
func TestAuditDocumentsHoldNoDigest(t *testing.T) {
	d := testDevice()
	d.Spec.State, d.Spec.EnrolledVia = StatePending, ViaBrowser
	d.Spec.Activation = &DeviceActivation{CodeSHA256: strings.Repeat("cc", 32), ExpiresAt: metav1.NewTime(testNow)}
	doc := string(d.AuditDocument())
	for _, secret := range []string{strings.Repeat("0d", 32), strings.Repeat("0e", 32), strings.Repeat("cc", 32), strings.Repeat("ab", 32), "sha256", "SHA256", "machineHash"} {
		if strings.Contains(doc, secret) {
			t.Errorf("the device document holds %s: %s", secret, doc)
		}
	}
	for _, want := range []string{`"id":"k7q2mfa5xw3c"`, `"group":"default/default"`, `"state":"pending"`, `"form":"header"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("the device document lacks %s: %s", want, doc)
		}
	}
	tok := string(testToken().AuditDocument())
	if strings.Contains(tok, strings.Repeat("0f", 32)) || strings.Contains(tok, "sha256") || !strings.Contains(tok, `"maxUses":1`) || !json.Valid([]byte(tok)) {
		t.Errorf("token document %s", tok)
	}
	if (*Device)(nil).AuditDocument() != nil || (*DeviceToken)(nil).AuditDocument() != nil {
		t.Error("nil has a document")
	}
}

func TestAgentPolicyDefaults(t *testing.T) {
	want := deviceproto.Policy{
		FailMode: "open", PortalBypassSeconds: 300, MaxPauseSeconds: 3600, UpdateChannel: "stable",
		InternalDomains: []string{}, TrustedNetworks: []deviceproto.TrustedNetwork{},
	}
	for name, s := range map[string]*public.DeviceSettings{"nil": nil, "empty": {}} {
		if got, notice := AgentPolicy(s); !reflect.DeepEqual(got, want) || notice != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if PrivateZonesAllowed(nil) || PrivateZonesAllowed(&public.DeviceSettings{PrivateZones: "follow"}) || !PrivateZonesAllowed(&public.DeviceSettings{PrivateZones: "allow"}) {
		t.Error("privateZones")
	}
}

func TestAgentPolicyIsAlwaysValid(t *testing.T) {
	zero, long := metav1.Duration{}, metav1.Duration{Duration: 1000 * time.Hour}
	good := public.DeviceTrustedNetwork{Name: "office", URL: "https://inside.corp.example/", SPKI: testPin}
	got, notice := AgentPolicy(&public.DeviceSettings{
		FailMode: "closed", PortalBypass: &zero, MaxPause: &long, Strict: true, UpdateChannel: "nightly", Notice: "Ask IT.",
		InternalDomains: []string{"Corp.Example.", "corp.example", "bad name", "a..b"},
		TrustedNetworks: []public.DeviceTrustedNetwork{good, {Name: "x", URL: "http://x.example", SPKI: testPin}, {Name: "x", URL: "https://x.example", SPKI: "sha256/x"}, {URL: "https://x.example", SPKI: testPin}},
	})
	want := deviceproto.Policy{
		FailMode: "closed", PortalBypassSeconds: 0, MaxPauseSeconds: 86400, Strict: true, UpdateChannel: "stable",
		InternalDomains: []string{"corp.example"}, TrustedNetworks: []deviceproto.TrustedNetwork{{Name: "office", URL: good.URL, SPKI: testPin}},
	}
	if !reflect.DeepEqual(got, want) || notice != "Ask IT." {
		t.Fatalf("%+v %q", got, notice)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, notice := AgentPolicy(&public.DeviceSettings{Notice: strings.Repeat("a", 501)}); notice != "" {
		t.Fatal("a notice that is too long was kept")
	}
}

func TestConfigTag(t *testing.T) {
	seed := deviceproto.Seed(deviceproto.SeedInput{Instance: "6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914"})
	tag := ConfigTag(seed, nil, testDevice())
	if !deviceproto.ValidTag(tag) {
		t.Fatalf("tag %q", tag)
	}
	// Every node of a cluster and every later release must compute the same value,
	// else each query makes the agent fetch its config again.
	if tag != "07a9ac9a2b177a73" {
		t.Fatalf("the encoding under the tag changed: %s", tag)
	}
	if ConfigTag(seed, &public.DeviceSettings{FailMode: "open", PrivateZones: "allow"}, testDevice()) != tag {
		t.Error("a default written out, or a value the agent never sees, changes the tag")
	}
	swapped := testDevice()
	swapped.Spec.Credentials[0], swapped.Spec.Credentials[1] = swapped.Spec.Credentials[1], swapped.Spec.Credentials[0]
	swapped.Spec.Owner, swapped.Spec.Group = "someone", "default/other"
	if ConfigTag(seed, nil, swapped) != tag {
		t.Error("the order of the credentials, the owner or the group's name changes the tag")
	}
	other := seed
	other[0]++
	for name, got := range map[string]string{
		"seed":     ConfigTag(other, nil, testDevice()),
		"settings": ConfigTag(seed, &public.DeviceSettings{Strict: true}, testDevice()),
		"notice":   ConfigTag(seed, &public.DeviceSettings{Notice: "x"}, testDevice()),
		"name":     ConfigTag(seed, nil, with(func(d *Device) { d.Spec.Name = "x" })),
		"display":  ConfigTag(seed, nil, with(func(d *Device) { d.Spec.DisplayName = "x" })),
		"creds":    ConfigTag(seed, nil, with(func(d *Device) { d.Spec.Credentials = d.Spec.Credentials[1:] })),
	} {
		if got == tag {
			t.Errorf("%s does not change the tag", name)
		}
	}
}

func with(change func(*Device)) *Device {
	d := testDevice()
	change(d)
	return d
}

// The spellings that this package repeats must be those of the packages that read
// them.
func TestSpellings(t *testing.T) {
	if devicecred.FormHeader.String() != FormHeader || devicecred.FormPath.String() != FormPath {
		t.Error("credential forms")
	}
	if string(deviceproto.StateActive) != string(StateActive) || string(deviceproto.StatePending) != string(StatePending) {
		t.Error("states")
	}
	for _, p := range deviceproto.Platforms() {
		d := with(func(d *Device) { d.Spec.Platform = string(p) })
		if err := d.Validate(); err != nil {
			t.Errorf("platform %s: %v", p, err)
		}
	}
	for _, v := range []string{public.DeviceFailOpen, public.DeviceFailClosed} {
		if !deviceproto.FailMode(v).Valid() {
			t.Errorf("fail mode %s", v)
		}
	}
	for _, v := range []string{public.DeviceChannelStable, public.DeviceChannelBeta, public.DeviceChannelManual} {
		if !deviceproto.UpdateChannel(v).Valid() {
			t.Errorf("channel %s", v)
		}
	}
	if MaxDisplayName != deviceproto.MaxDisplayName {
		t.Error("display name limits differ")
	}
}
