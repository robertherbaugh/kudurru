package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The defaults of ClientGroup.spec.devices (dev-docs/device-agent.md 4.3).
const (
	DefaultPortalBypass = 5 * time.Minute
	DefaultMaxPause     = time.Hour
)

// AgentPolicy turns the settings of a client group into the policy and the notice
// of the agent's config, with every default filled in; nil settings are all
// defaults. It is the only place that knows the defaults.
//
// The result is always valid for deviceproto.Policy.Validate, apart from
// RemovalCodeHash: when Protected is true, the caller, which has the encryption key,
// fills it in with deviceproto.RemovalCodeHash. A value that the object validation
// would refuse is replaced by its default or left out, because an agent drops a
// config with one bad value completely, and that would cut a whole group off from
// later changes. Domains are lower-cased, lose a trailing dot and are listed once.
func AgentPolicy(settings *public.DeviceSettings) (policy deviceproto.Policy, notice string) {
	s := public.DeviceSettings{}
	if settings != nil {
		s = *settings
	}
	policy = deviceproto.Policy{
		FailMode:            deviceproto.FailMode(s.FailMode),
		PortalBypassSeconds: seconds(s.PortalBypass, DefaultPortalBypass, deviceproto.MaxPortalBypassSecs),
		MaxPauseSeconds:     seconds(s.MaxPause, DefaultMaxPause, deviceproto.MaxPauseSecs),
		Strict:              s.Strict,
		Protected:           s.Protected,
		InternalDomains:     []string{},
		TrustedNetworks:     []deviceproto.TrustedNetwork{},
		UpdateChannel:       deviceproto.UpdateChannel(s.UpdateChannel),
	}
	if !policy.FailMode.Valid() {
		policy.FailMode = deviceproto.FailOpen
	}
	if !policy.UpdateChannel.Valid() {
		policy.UpdateChannel = deviceproto.ChannelStable
	}
	for _, d := range s.InternalDomains {
		d = strings.ToLower(strings.TrimSuffix(d, "."))
		if deviceproto.ValidDomain(d) && !slices.Contains(policy.InternalDomains, d) && len(policy.InternalDomains) < deviceproto.MaxInternalDomains {
			policy.InternalDomains = append(policy.InternalDomains, d)
		}
	}
	for _, n := range s.TrustedNetworks {
		if _, ok := deviceproto.ParsePin(n.SPKI); !ok || n.Name == "" || !text(n.Name, deviceproto.MaxNetworkName) || deviceproto.CheckURL(n.URL) != nil ||
			len(policy.TrustedNetworks) == deviceproto.MaxTrustedNetworks {
			continue
		}
		policy.TrustedNetworks = append(policy.TrustedNetworks, deviceproto.TrustedNetwork{Name: n.Name, URL: n.URL, SPKI: n.SPKI})
	}
	if utf8.ValidString(s.Notice) && utf8.RuneCountInString(s.Notice) <= deviceproto.MaxNotice {
		notice = s.Notice
	}
	return policy, notice
}

// PrivateZonesAllowed reports whether a verified device of the group passes a zone's
// allowOnlyPrivate rule (dev-docs/device-agent.md 6.4). The default is no.
func PrivateZonesAllowed(settings *public.DeviceSettings) bool {
	return settings != nil && settings.PrivateZones == public.DevicePrivateZonesAllow
}

func seconds(d *metav1.Duration, unset time.Duration, limit int) int {
	v := unset
	if d != nil {
		v = d.Duration
	}
	return min(max(int(v/time.Second), 0), limit)
}

// ConfigTag is the tag of a device's config: 16 lower-case hexadecimal digits that
// are the same on every node for the same content (dev-docs/device-agent.md 5.9.3).
// The header Kudurru-Config of a DNS answer, the ETag and Config.Tag all come from
// this one function; if two of them were computed in different ways, every agent
// would fetch its config with every query.
//
// seed is deviceproto.Seed of the instance, the resolved endpoints, the pins and the
// logging. settings are those of the device's client group, nil when it has none or
// does not exist and no default group replaces it. The tag also covers the device's
// two names and its credential IDs. It does not cover Rotate, nor privateZones,
// which the agent never sees.
func ConfigTag(seed [32]byte, settings *public.DeviceSettings, d *Device) string {
	policy, notice := AgentPolicy(settings)
	in := struct {
		Policy      deviceproto.Policy `json:"policy"`
		Notice      string             `json:"notice"`
		Name        string             `json:"name"`
		DisplayName string             `json:"displayName"`
		Credentials []string           `json:"credentials"`
	}{Policy: policy, Notice: notice, Name: d.Spec.Name, DisplayName: strings.ToValidUTF8(d.Spec.DisplayName, "\ufffd")}
	for _, c := range d.Spec.Credentials {
		in.Credentials = append(in.Credentials, c.ID)
	}
	slices.Sort(in.Credentials)
	h := sha256.New()
	h.Write([]byte("kudurru/devices-config-tag/v1\x00"))
	h.Write(seed[:])
	// Encoding cannot fail: every string above is valid UTF-8.
	b, _ := deviceproto.Encode(in)
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))[:16]
}
