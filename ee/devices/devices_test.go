package devices

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// The transaction of SQLite fits Tx but for RecordAudit, which cmd/kudurru adds.
var _ interface {
	Get(ctx context.Context, key store.Key, into store.Object) error
	List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error)
	Apply(ctx context.Context, obj store.Object, opts store.ApplyOptions) (store.Object, error)
	Delete(ctx context.Context, key store.Key, opts store.DeleteOptions) error
} = (*sqlite.CommandTx)(nil)

type nothing struct{}

func (nothing) Run(context.Context, Command, func(context.Context, Tx) error) error { return nil }
func (nothing) DeviceByCredential(context.Context, string) (*devicev1.Device, error) {
	return nil, store.ErrNotFound
}
func (nothing) Get(context.Context, store.Key, store.Object) error { return store.ErrNotFound }
func (nothing) List(context.Context, store.Kind, store.ListOptions) (store.ObjectList, error) {
	return store.ObjectList{}, nil
}
func (nothing) Status() license.Status                  { return license.Status{} }
func (nothing) CheckNew(context.Context, Tx, int) error { return nil }
func (nothing) CheckNodes(context.Context) error        { return nil }

func options() Options {
	return Options{
		Runner: nothing{}, Reader: nothing{}, License: nothing{}, Key: make([]byte, 32),
		Settings: func(context.Context) (*config.Config, error) { return &config.Config{}, nil },
		Instance: func(context.Context) (string, error) { return "i", nil },
		Pins:     func() []string { return nil },
	}
}

func TestNewRequires(t *testing.T) {
	if _, err := New(options()); err != nil {
		t.Fatal(err)
	}
	for name, clear := range map[string]func(*Options){
		"runner": func(o *Options) { o.Runner = nil }, "reader": func(o *Options) { o.Reader = nil },
		"license": func(o *Options) { o.License = nil }, "settings": func(o *Options) { o.Settings = nil },
		"instance": func(o *Options) { o.Instance = nil }, "key": func(o *Options) { o.Key = nil },
		"pins": func(o *Options) { o.Pins = nil },
	} {
		o := options()
		clear(&o)
		if _, err := New(o); err == nil {
			t.Errorf("no error without %s", name)
		}
	}
}

func TestHandlerRefusesEverything(t *testing.T) {
	service, err := New(options())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHandler(HandlerOptions{Service: service}); err == nil {
		t.Error("no error without Seen and Report")
	}
	handler, err := NewHandler(HandlerOptions{
		Service: service,
		Seen:    func(string, netip.Addr) {},
		Report:  func(string, deviceproto.Status) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, deviceproto.BasePath+"/hello", nil))
	if w.Code != http.StatusNotFound || w.Body.Len() != 0 {
		t.Errorf("status %d, body %q", w.Code, w.Body)
	}
}

// The payload of the member command devices.agent survives the way to the primary.
func TestAgentCommandJSON(t *testing.T) {
	in := AgentCommand{Enroll: &EnrollCommand{
		Token: &Proof{ID: "t4m6zqp2hd7n", SHA256: "ab"}, Format: 1, Source: netip.MustParseAddr("2001:db8::1"),
		Request: deviceproto.EnrollRequest{Activation: deviceproto.ActivationToken},
	}}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out AgentCommand
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if out.Rotate != nil || out.Leave != nil || out.Enroll == nil || *out.Enroll.Token != *in.Enroll.Token ||
		out.Enroll.Source != in.Enroll.Source || out.Enroll.Request != in.Enroll.Request {
		t.Errorf("got %s", data)
	}
}
