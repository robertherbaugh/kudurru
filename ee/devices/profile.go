package devices

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	profileApple   = "apple"
	profileWindows = "windows"
)

// CreateDeviceProfile implements api.Devices (dev-docs/device-agent.md 5.14).
func (s *Service) CreateDeviceProfile(ctx context.Context, request api.DeviceProfileRequest, _ api.DeviceCaller) (*api.DeviceProfile, error) {
	if request.Platform != profileApple && request.Platform != profileWindows {
		return nil, invalid("platform: use apple or windows")
	}
	cfg, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	endpoint, err := webEndpoint(cfg, request.Endpoint)
	if err != nil {
		return nil, err
	}
	// The addresses are looked up before the transaction, which must not wait for the
	// network.
	addresses := s.addresses(ctx, endpoint, request.Platform == profileWindows)

	var stored *devicev1.Device
	wire := ""
	err = s.change(ctx, []string{verbEnroll}, func(ctx context.Context, w *work) error {
		if endpoint, err = webEndpoint(w.cfg, request.Endpoint); err != nil {
			return err
		}
		group := w.cfg.Devices.DefaultGroup
		if request.Group != "" {
			if err := w.checkGroup(ctx, request.Group); err != nil {
				return err
			}
			group = request.Group
		}
		if err := s.opts.License.CheckNew(ctx, w.tx, w.counted(nil)); err != nil {
			return err
		}
		secret, id := devicecred.Generate(devicecred.FormPath)
		d := &devicev1.Device{
			ObjectMeta: metav1.ObjectMeta{Name: id},
			Spec: devicev1.DeviceSpec{
				Name: w.name(slug(request.DisplayName), ""), DisplayName: request.DisplayName, Owner: request.Owner, Group: group,
				State: devicev1.StateActive, Kind: devicev1.DeviceKindProfile, Platform: devicev1.PlatformOther,
				Credentials: []devicev1.DeviceCredential{{ID: id, Form: devicev1.FormPath, SHA256: devicecred.Hash(secret), CreatedAt: metav1.NewTime(w.now)}},
				EnrolledAt:  metav1.NewTime(w.now), EnrolledVia: devicev1.ViaProfile,
			},
		}
		if request.Platform == profileWindows {
			d.Spec.Platform = devicev1.PlatformWindows
		}
		if !w.room(d, nil) {
			return conflict(fmt.Sprintf("the server stores at most %d devices", devicev1.MaxDevices), "revoke devices that are not used any more")
		}
		if err := w.sweep(ctx, d.Spec.Name, id); err != nil {
			return err
		}
		if stored, err = w.put(ctx, d); err != nil {
			return err
		}
		wire = secret
		return w.record(ctx, "device.profile", nil, stored, "")
	})
	if err != nil {
		return nil, err
	}

	link := escaped(strings.TrimSuffix(endpoint.DNS, "/")) + "/" + wire
	out := &api.DeviceProfile{Device: *s.describe(ctx, stored), Addresses: []string{}}
	if request.Platform == profileApple {
		out.Filename = stored.Spec.Name + ".mobileconfig"
		out.ContentType = "application/x-apple-aspen-config"
		out.ContentBase64 = base64.StdEncoding.EncodeToString(appleProfile(stored, link, addresses))
		return out, nil
	}
	out.Template, out.Addresses = link, addresses
	out.Instructions = windowsInstructions(link, addresses)
	return out, nil
}

// escaped percent-encodes what a URL cannot hold as it is, above all spaces and every
// character outside of ASCII.
func escaped(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return url.PathEscape(link)
	}
	return u.String()
}

// webEndpoint finds the endpoint of a native profile. Neither Apple's nor Microsoft's
// resolver accepts a pin.
func webEndpoint(cfg *config.Config, id string) (deviceproto.Endpoint, error) {
	if !cfg.Devices.Enabled {
		return deviceproto.Endpoint{}, conflict("managed devices are off", "set devices.enabled, or use Add a device on the Devices page")
	}
	for _, e := range cfg.DeviceEndpoints() {
		if e.ID != id {
			continue
		}
		if e.Trust != deviceproto.TrustWebPKI {
			return e, conflict("the endpoint "+id+" uses a key that kudurru made itself, and a native profile cannot check it",
				"use an endpoint with a certificate that every computer trusts (trust: webpki), or the kudurru agent")
		}
		return e, nil
	}
	return deviceproto.Endpoint{}, conflict("there is no endpoint "+id, "devices.endpoints lists them")
}

// addresses are the fixed addresses of an endpoint, or the address in its URL. Windows
// needs one in any case, so lookup asks for those of the host name.
func (s *Service) addresses(ctx context.Context, e deviceproto.Endpoint, lookup bool) []string {
	if len(e.Addresses) > 0 {
		return e.Addresses
	}
	out := []string{}
	u, err := url.Parse(e.DNS)
	if err != nil {
		return out
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil {
		return []string{a.Unmap().String()}
	}
	if !lookup {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	found, _ := s.lookup(ctx, u.Hostname())
	for _, a := range found {
		out = append(out, a.Unmap().String())
	}
	return out
}

// appleProfile writes a configuration profile with one DNS settings payload.
func appleProfile(d *devicev1.Device, link string, addresses []string) []byte {
	var b plist
	b.start()
	b.open("dict")
	b.text("PayloadType", "Configuration")
	b.number("PayloadVersion", 1)
	b.text("PayloadIdentifier", "io.kudurru.device."+d.Name)
	b.text("PayloadUUID", payloadUUID("profile", d.Name))
	b.text("PayloadDisplayName", "kudurru DNS")
	b.text("PayloadDescription", "Sends the DNS queries of this device to your kudurru server. The profile holds a secret; do not pass it on.")
	b.key("PayloadContent")
	b.open("array")
	b.open("dict")
	b.text("PayloadType", "com.apple.dnsSettings.managed")
	b.number("PayloadVersion", 1)
	b.text("PayloadIdentifier", "io.kudurru.device."+d.Name+".dns")
	b.text("PayloadUUID", payloadUUID("dns", d.Name))
	b.text("PayloadDisplayName", "kudurru DNS over HTTPS")
	b.key("DNSSettings")
	b.open("dict")
	b.text("DNSProtocol", "HTTPS")
	if len(addresses) > 0 {
		b.key("ServerAddresses")
		b.open("array")
		for _, a := range addresses {
			b.element("string", a)
		}
		b.shut("array")
	}
	b.text("ServerURL", link)
	b.shut("dict")
	b.shut("dict")
	b.shut("array")
	b.shut("dict")
	return b.end()
}

// plist writes an XML property list. Every value is escaped.
type plist struct {
	out   strings.Builder
	depth int
}

func (p *plist) start() {
	p.out.WriteString(xml.Header)
	p.out.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	p.out.WriteString(`<plist version="1.0">` + "\n")
}

func (p *plist) end() []byte {
	p.out.WriteString("</plist>\n")
	return []byte(p.out.String())
}

func (p *plist) line(s string) { p.out.WriteString(strings.Repeat("  ", p.depth) + s + "\n") }

func (p *plist) open(name string) { p.line("<" + name + ">"); p.depth++ }

func (p *plist) shut(name string) { p.depth--; p.line("</" + name + ">") }

func (p *plist) element(name, value string) {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(value)) // a strings.Builder never fails
	p.line("<" + name + ">" + b.String() + "</" + name + ">")
}

func (p *plist) key(name string) { p.element("key", name) }

func (p *plist) text(name, value string) { p.key(name); p.element("string", value) }

func (p *plist) number(name string, value int) { p.key(name); p.element("integer", fmt.Sprint(value)) }

// payloadUUID is a UUID of version 8 that belongs to the device, so that a second
// download of the same device replaces the first instead of standing beside it.
func payloadUUID(use, id string) string {
	sum := sha256.Sum256([]byte("kudurru-profile:" + use + ":" + id))
	b := sum[:16]
	b[6], b[8] = b[6]&0x0f|0x80, b[8]&0x3f|0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
}

// windowsInstructions are the lines an administrator runs. They are fixed text with the
// URL and the addresses, in single quotes, in which PowerShell knows no other special
// character. It takes the typographic quotes U+2018 to U+201B for the same quote; the
// escaped URL and an IP address hold only ASCII.
func windowsInstructions(link string, addresses []string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	missing := len(addresses) == 0
	if missing {
		addresses = []string{"ADDRESS"}
	}
	var b strings.Builder
	b.WriteString("Run these lines in PowerShell as administrator. They need Windows 11 or Windows Server 2022.\n")
	if missing {
		b.WriteString("Write the IP address of the server in place of ADDRESS.\n")
	}
	b.WriteString("\n# 1. Tell Windows that this server speaks DNS over HTTPS.\n")
	quoted := make([]string, 0, len(addresses))
	for _, a := range addresses {
		quoted = append(quoted, quote(a))
		b.WriteString("netsh dns add encryption server=" + quote(a) + " dohtemplate=" + quote(link) + " autoupgrade=yes udpfallback=no\n")
	}
	b.WriteString("\n# 2. Use it on every active connection.\n")
	b.WriteString("Get-NetAdapter | Where-Object Status -eq 'Up' | Set-DnsClientServerAddress -ServerAddresses " + strings.Join(quoted, ",") + "\n")
	b.WriteString("\n# 3. Optional: refuse DNS without encryption.\n")
	b.WriteString(`reg add 'HKLM\SOFTWARE\Policies\Microsoft\Windows NT\DNSClient' /v DoHPolicy /t REG_DWORD /d 3 /f` + "\n")
	return b.String()
}

// lookupTimeout bounds one name lookup for a suggestion.
const lookupTimeout = 2 * time.Second
