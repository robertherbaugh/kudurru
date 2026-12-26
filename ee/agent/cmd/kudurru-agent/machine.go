package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/engine"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/version"
)

// machine is the cli.System of a real system, and with other fields that of a test.
type machine struct {
	newOS   func(platform.Options) (platform.OS, error)
	dir     func() (string, error)
	managed func() (store.Managed, store.Problem, error)
	listen  func(admin bool) (net.Listener, error)
	dial    func(ctx context.Context, admin bool) (net.Conn, error)
	user    func(net.Conn) (string, error)
	log     func(*store.Store) (w io.Writer, done func(), err error)
	service manager
	stderr  io.Writer             // for the warnings of a command
	tune    func(*engine.Options) // only tests set it
}

// engine makes the engine for the service or for a command.
func (m *machine) engine(o engine.Options) (*engine.Agent, error) {
	o.Version, o.Managed = version.Get().Version, m.managed
	if m.tune != nil {
		m.tune(&o)
	}
	return engine.New(o)
}

// manager is what the program needs from the service manager of the system. systemService
// implements it in a file for each system.
type manager interface {
	// host runs serve as the service. ctx of serve ends when the system wants the service
	// to end. serve calls up once, when it answers its control endpoints; it does not wait
	// for a network. healthy is for a watchdog: an error means that the process should be
	// started again.
	host(ctx context.Context, serve func(ctx context.Context, up func(healthy func(context.Context) error)) error) error
	// allowed refuses an installation that this system must not have, before anything of it
	// is on the computer.
	allowed(o cli.InstallOptions) error
	// register makes the system start program at every boot, and now. With o.Packaged the
	// installer has done that, and only what it cannot do is left.
	register(ctx context.Context, program string, o cli.InstallOptions) error
	// stop ends the service and keeps it from being started again before the next boot. A
	// service that does not run or does not exist is a success.
	stop(ctx context.Context) error
	// unregister removes the service and the folder of the program that
	// platform.OS.InstallProgram made.
	unregister(ctx context.Context) error
}

// Run implements cli.System.
func (m *machine) Run(ctx context.Context) error { return m.service.host(ctx, m.serve) }

// serve is the service.
func (m *machine) serve(ctx context.Context, up func(healthy func(context.Context) error)) (err error) {
	dir, err := m.dir()
	if err != nil {
		return err
	}
	st, ring, level := store.New(dir), new(engine.Ring), new(slog.LevelVar)
	logs := &fan{to: []io.Writer{ring}}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: level}))
	sys, err := m.newOS(platform.Options{StateDir: dir, Journal: st.Journal(), Logger: logger})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, sys.Close()) }()
	if err := sys.PrepareState(); err != nil {
		return err
	}
	st.SetSealer(sys)

	// The endpoints first: they also keep a second service from starting.
	admin, err := m.listen(true)
	if err != nil {
		return err
	}
	status, err := m.listen(false)
	if err != nil {
		return errors.Join(err, admin.Close())
	}
	if file, done, err := m.log(st); err == nil {
		defer done()
		logs.add(file, ring.Bytes())
	} else {
		// The system may ask the stub already, so a full disk must not keep the agent away.
		logger.Error("the log is only kept in memory", "error", err)
	}

	info := version.Get()
	logger.Info("the Kudurru Agent starts", "version", info.Version, "commit", info.Commit, "platform", info.Platform)
	agent, err := m.engine(engine.Options{OS: sys, Store: st, Logger: logger, Level: level, Log: ring})
	if err != nil {
		return errors.Join(err, admin.Close(), status.Close())
	}
	// A command gets its answer also from a service that is ending, so the endpoints close
	// last.
	answering, hush := context.WithCancel(context.WithoutCancel(ctx))
	server := ipc.NewServer(agent.Handle)
	var serving sync.WaitGroup
	broken := make(chan error, 2)
	for l, isAdmin := range map[net.Listener]bool{admin: true, status: false} {
		serving.Go(func() {
			if err := server.Serve(answering, l, isAdmin, m.user); err != nil {
				logger.Error("a control endpoint has failed", "admin", isAdmin, "error", err)
				broken <- fmt.Errorf("a control endpoint has failed: %w", err)
				agent.Stop() // the system starts a service again that ends with an error
			}
		})
	}
	up(agent.Healthy)
	err = agent.Run(ctx)
	hush()
	serving.Wait()
	close(broken)
	for e := range broken {
		err = errors.Join(err, e)
	}
	logger.Info("the Kudurru Agent has ended", "error", err)
	return err
}

// fan writes the log to several places. One that fails does not keep it from the others.
type fan struct {
	mu sync.Mutex
	to []io.Writer
}

func (f *fan) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.to {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

func (f *fan) add(w io.Writer, before []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(before) > 0 {
		_, _ = w.Write(before)
	}
	f.to = append(f.to, w)
}

// offline opens the state for a command. The caller has made sure that no service runs, or
// only reads.
func (m *machine) offline(unattended bool, f func(platform.OS, *engine.Agent) error) error {
	dir, err := m.dir()
	if err != nil {
		return err
	}
	st := store.New(dir)
	logger := slog.New(slog.NewTextHandler(m.stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	sys, err := m.newOS(platform.Options{StateDir: dir, Journal: st.Journal(), Logger: logger})
	if err != nil {
		return err
	}
	st.SetSealer(sys)
	agent, err := m.engine(engine.Options{OS: sys, Store: st, Logger: logger, Unattended: unattended})
	if err == nil {
		err = f(sys, agent)
	}
	return errors.Join(err, sys.Close())
}

// Install implements cli.System.
func (m *machine) Install(ctx context.Context, o cli.InstallOptions) (program string, err error) {
	if err := m.service.allowed(o); err != nil {
		return "", err
	}
	err = m.offline(false, func(sys platform.OS, agent *engine.Agent) error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		// Only this path is ever registered, never the one that somebody started (11.10,
		// rule 1).
		if program, err = sys.InstallProgram(self); err != nil {
			return err
		}
		if err := sys.PrepareState(); err != nil {
			return err
		}
		if o.Link != "" {
			if err := agent.Prepare(ctx, o.Link, o.Reenroll, o.Code); err != nil {
				return err
			}
		}
		return m.service.register(ctx, program, o)
	})
	return program, err
}

// Allowed implements cli.System.
func (m *machine) Allowed(ctx context.Context, code string) error {
	return m.offline(false, func(_ platform.OS, agent *engine.Agent) error { return agent.Allowed(ctx, code) })
}

// Stop implements cli.System. A service that the system does not manage, or not any more,
// answers "stop" and then still writes its files. Its endpoints close after that.
func (m *machine) Stop(ctx context.Context) error {
	if err := m.service.stop(ctx); err != nil {
		return err
	}
	for range 200 {
		conn, err := m.dial(ctx, false)
		if err != nil {
			break
		}
		_ = conn.Close()
		time.Sleep(50 * time.Millisecond)
	}
	return ctx.Err()
}

// Restore implements cli.System.
func (m *machine) Restore(ctx context.Context, code string) error {
	return m.offline(false, func(_ platform.OS, agent *engine.Agent) error { return agent.Restore(ctx, code) })
}

// Uninstall implements cli.System.
func (m *machine) Uninstall(ctx context.Context, o cli.UninstallOptions) error {
	err := m.offline(o.Unattended, func(_ platform.OS, agent *engine.Agent) error {
		if o.KeepState {
			return agent.Restore(ctx, o.Code)
		}
		return agent.Remove(ctx, o.Code)
	})
	if err != nil {
		return err // the service stays registered: it knows how to put DNS right
	}
	if !o.KeepState {
		if dir, err := m.dir(); err == nil {
			// Empty now. If somebody put something there, it is not ours to delete.
			if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
				slog.New(slog.NewTextHandler(m.stderr, nil)).Warn("the state folder stays", "error", err)
			}
		}
	}
	if o.Packaged {
		return nil
	}
	return m.service.unregister(ctx)
}
