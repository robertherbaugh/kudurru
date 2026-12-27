package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
)

// The credential of a device whose profile names the port of the API is in no log line,
// also when the request makes a handler panic.
func TestPathCredentialIsNotLogged(t *testing.T) {
	wire, _ := devicecred.Generate(devicecred.FormPath)
	secret := wire[strings.LastIndex(wire, "-")+1:]
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := newHarness(t, func(o *Options) { o.Logger = logger })
	for _, path := range []string{"/dns-query/" + wire, "/dns-query/" + strings.ToUpper(wire), "/api/v1/clients/" + wire + "/x", "/" + wire + "."} {
		out.Reset()
		h.srv.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://kudurru.test"+path, nil))
		log := out.String()
		if strings.Contains(strings.ToLower(log), secret) || !strings.Contains(log, "kdd-<redacted>") {
			t.Errorf("GET %s left\n%s", strings.Replace(path, wire, "<credential>", 1), log)
		}
	}

	out.Reset()
	boom := recoverMW(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	boom.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://kudurru.test/dns-query/"+wire, http.NoBody))
	if log := out.String(); strings.Contains(log, secret) || !strings.Contains(log, "path=/dns-query/kdd-<redacted>") && !strings.Contains(log, `path="/dns-query/kdd-<redacted>"`) {
		t.Error("the log of a panic does not have the redacted path")
	}
	for _, same := range []string{"", "/", "/api/v1/zones/kdd-lab", "/dns-query/laptop"} {
		if got := recordedPath(same); got != same {
			t.Errorf("recordedPath(%q) = %q", same, got)
		}
	}
}
