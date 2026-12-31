package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/dnsserver"
)

// deviceListenerRetry is how often a devices listener that could not start tries again.
const deviceListenerRetry = 30 * time.Second

// deviceListenerLimits are the limits of a listener that may face the Internet and keeps
// the connections of laptops open (dev-docs/device-agent.md 7.1).
var deviceListenerLimits = dnsserver.Limits{
	HTTPMaxConns: 4096, QUICMaxConns: 4096,
	IdleTimeout: 5 * time.Minute, QUICIdleTimeout: 2 * time.Minute,
}

// deviceListener runs the devices listener while the cluster setting devices.enabled is
// true and follows it without a restart. A listener that cannot start stops neither the
// node nor its readiness: it is reported and tried again.
type deviceListener struct {
	runtime *deviceRuntime
	// dns answers queries, as on every other listener. It is set before run.
	dns     *dnsserver.Handler
	sockets int
	retry   time.Duration
	wake    chan struct{}

	mu    sync.Mutex
	state api.DeviceListenerState
}

func newDeviceListener(d *deviceRuntime) *deviceListener {
	return &deviceListener{runtime: d, retry: deviceListenerRetry, wake: make(chan struct{}, 1), state: api.DeviceListenerState{
		State: api.DeviceListenerOff, Address: d.host.Listeners.Devices.Address, HTTP3: d.host.Listeners.Devices.HTTP3}}
}

// changed makes run look at the settings again.
func (l *deviceListener) changed() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// State is devices.Options.Listener.
func (l *deviceListener) State() api.DeviceListenerState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *deviceListener) set(state, address string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state.State, l.state.Address, l.state.Error = state, address, ""
	if err != nil {
		l.state.Error = err.Error()
	}
}

// deviceServer is one start of the listener.
type deviceServer struct {
	stop context.CancelFunc
	done chan error // the one result of Run
}

// run starts and stops the listener until ctx ends.
func (l *deviceListener) run(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case <-l.runtime.applied: // the settings of the store are known
	}
	configured, log := l.runtime.host.Listeners.Devices.Address, l.runtime.logger
	var server *deviceServer
	var again time.Time // no start before
	failed := func(err error) {
		if l.State().Error != err.Error() { // once, not every 30 seconds
			log.Error("the devices listener is not running; laptops cannot reach this node", "address", configured, "error", err)
		}
		l.set(api.DeviceListenerFailed, configured, err)
		again = time.Now().Add(l.retry)
	}
	defer func() {
		if server != nil {
			server.close(log)
		}
	}()
	for {
		wanted := configured != "" && l.runtime.settings.Load().Devices.Enabled
		switch {
		case !wanted && server != nil:
			server.close(log)
			server = nil
			log.Info("devices listener stopped: devices.enabled is false")
			fallthrough
		case !wanted:
			l.set(api.DeviceListenerOff, configured, nil)
		case server == nil && !time.Now().Before(again):
			next, address, err := l.start(ctx)
			if err != nil {
				failed(err)
				break
			}
			server = next
			l.set(api.DeviceListenerListening, address, nil)
			log.Info("devices listener started", "address", address, "http3", l.runtime.host.Listeners.Devices.HTTP3)
		}
		var ended <-chan error
		var retry <-chan time.Time
		switch {
		case server != nil:
			ended = server.done
		case wanted:
			retry = time.After(time.Until(again))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-l.wake:
			again = time.Time{} // the change may be what was missing
		case <-retry:
		case err := <-ended:
			server.stop()
			server = nil
			if err == nil {
				err = errors.New("the listener ended")
			}
			failed(err)
		}
	}
}

// close stops the listener and waits for the requests in progress.
func (s *deviceServer) close(log *slog.Logger) {
	s.stop()
	if err := <-s.done; err != nil {
		log.Debug("the devices listener ended with an error", "error", err)
	}
}

// start binds a new listener and serves it. The certificate is made here, so a node whose
// encryption key is missing says so when devices are turned on.
func (l *deviceListener) start(ctx context.Context) (*deviceServer, string, error) {
	d := l.runtime
	own := d.host.Listeners.Devices
	certs, err := devicetls.New(devicetls.Options{
		Key: d.key, PreviousKey: d.prev, CertFile: own.TLS.CertFile, KeyFile: own.TLS.KeyFile,
		Names:  func() []string { return devicetls.EndpointNames(d.settings.Load().DeviceEndpoints()) },
		Logger: d.logger,
	})
	if err != nil {
		return nil, "", err
	}
	registry, err := dnsserver.NewRegistry(dnsserver.Options{Handler: l.dns, Logger: d.logger, Limits: deviceListenerLimits, Sockets: l.sockets})
	if err != nil {
		return nil, "", err
	}
	protocols := []dnsserver.Protocol{dnsserver.ProtoDoH}
	if own.HTTP3 {
		protocols = append(protocols, dnsserver.ProtoDoH3)
	}
	for _, p := range protocols {
		if err := registry.Add(dnsserver.Spec{
			Protocol: p, Address: own.Address, Path: deviceproto.DNSPath, Devices: dnsserver.DevicesOnly,
			Certificates: certs.GetCertificate, Fallback: d.agent,
		}); err != nil {
			return nil, "", err
		}
	}
	if err := registry.Bind(); err != nil {
		return nil, "", err
	}
	serve, stop := context.WithCancel(ctx)
	server := &deviceServer{stop: stop, done: make(chan error, 1)}
	go func() { server.done <- registry.Run(serve) }()
	return server, registry.Addr(dnsserver.ProtoDoH).String(), nil
}
