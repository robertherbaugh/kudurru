package dnsserver

import (
	"crypto/tls"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/config"
)

func TestDeviceSpecsFromConfig(t *testing.T) {
	var l config.Listeners
	for _, mode := range []string{"", config.DevicesOff, config.DevicesAllow, config.DevicesOnly} {
		l.DoH = append(l.DoH, config.HTTPListener{Address: "127.0.0.1:443", Devices: mode})
		l.DoH3 = append(l.DoH3, config.HTTPListener{Address: "127.0.0.1:443", Devices: mode})
	}
	var got []DeviceMode
	for _, s := range SpecsFromConfig(l) {
		got = append(got, s.Devices)
	}
	want := []DeviceMode{DevicesOff, DevicesOff, DevicesAllow, DevicesOnly}
	if !slices.Equal(got, append(want, want...)) {
		t.Errorf("modes %v", got)
	}
	for _, m := range want {
		if deviceMode(m.String()) != m {
			t.Errorf("mode %d has the name %q", m, m)
		}
	}
}

func TestDeviceSpecRules(t *testing.T) {
	certificates := func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return nil, nil }
	files := func(p Protocol) Spec {
		return Spec{Protocol: p, Address: "127.0.0.1:0", CertFile: "c", KeyFile: "k"}
	}
	for name, tc := range map[string]struct {
		base Spec
		set  func(*Spec)
		want string // part of the error; empty: valid
	}{
		"devices on DoH":            {files(ProtoDoH), func(s *Spec) { s.Devices = DevicesOnly }, ""},
		"devices on DoH3":           {files(ProtoDoH3), func(s *Spec) { s.Devices = DevicesAllow }, ""},
		"devices on DoT":            {files(ProtoDoT), func(s *Spec) { s.Devices = DevicesAllow }, "require a DoH"},
		"devices on TCP":            {Spec{Protocol: ProtoTCP, Address: "127.0.0.1:0"}, func(s *Spec) { s.Devices = DevicesOnly }, "require a DoH"},
		"unknown mode":              {files(ProtoDoH), func(s *Spec) { s.Devices = 9 }, "unknown device mode"},
		"path with a slash":         {files(ProtoDoH), func(s *Spec) { s.Path, s.Devices = "/dns-query/", DevicesAllow }, "must not end with /"},
		"certificate function":      {Spec{Protocol: ProtoDoH, Address: "127.0.0.1:0"}, func(s *Spec) { s.Certificates = certificates }, ""},
		"no certificate":            {Spec{Protocol: ProtoDoH, Address: "127.0.0.1:0"}, func(s *Spec) { s.Devices = DevicesOnly }, "needs tls.certFile"},
		"two certificate sources":   {files(ProtoDoH), func(s *Spec) { s.Certificates = certificates }, "both"},
		"certificate function, DoQ": {Spec{Protocol: ProtoDoQ, Address: "127.0.0.1:0"}, func(s *Spec) { s.Certificates = certificates }, "require a DoH"},
		"fallback on DoH":           {files(ProtoDoH), func(s *Spec) { s.Fallback = http.NotFoundHandler() }, ""},
		"fallback on DoT":           {files(ProtoDoT), func(s *Spec) { s.Fallback = http.NotFoundHandler() }, "require a DoH"},
	} {
		s := tc.base
		tc.set(&s)
		err := s.validate()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if l := (Limits{HTTPMaxConns: -1}).withDefaults(); l.HTTPMaxConns != 0 {
		t.Errorf("a negative limit became %d", l.HTTPMaxConns)
	}
}
