package oswin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

const testService = "KudurruAgentTest"

// TestMain lets the test program be the service that TestService registers. What the
// service does comes from a file beside it.
func TestMain(m *testing.M) {
	if len(os.Args) != 2 || os.Args[1] != "run" {
		os.Exit(m.Run())
	}
	if asService, err := svc.IsWindowsService(); !wine() && (err != nil || !asService) {
		os.Exit(5)
	}
	self, err := os.Executable()
	if err != nil {
		os.Exit(3)
	}
	what, _ := os.ReadFile(filepath.Join(filepath.Dir(self), "mode")) //nolint:gosec // G304: made by the test
	h := &host{ctx: context.Background(), serve: func(ctx context.Context, up func(func(context.Context) error)) error {
		up(func(context.Context) error {
			if string(what) == "sick" {
				return errors.New("sick")
			}
			return nil
		})
		switch string(what) {
		case "fails":
			return errors.New("failed")
		case "hangs":
			select {}
		}
		<-ctx.Done()
		return nil
	}}
	if err := svc.Run(testService, h); err != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

// TestService registers a service for a moment, so it runs only where package systemtest
// does.
func TestService(t *testing.T) {
	if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") != "1" {
		t.Skip("KUDURRU_AGENT_SYSTEM_TESTS=1 is not set")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "a service.exe") // with a space, as in "Program Files"
	b, err := os.ReadFile(self)                    //nolint:gosec // G304: this program
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, b, 0o600); err != nil { //nolint:gosec // G703: a folder of the test
		t.Fatal(err)
	}
	mode := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "mode"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mode("good")
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Disconnect() }()
	t.Cleanup(func() { _ = unregister(context.Background(), testService) })

	for i := range 2 { // new, and over itself
		if i == 1 && wine() {
			break // it cannot tell what is registered
		}
		if err := register(t.Context(), testService, program, false); err != nil {
			t.Fatal(err)
		}
	}
	s, err := m.OpenService(testService)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if c, err := s.Config(); wine() {
		t.Log("Wine: no look at the settings")
	} else if err != nil {
		t.Fatal(err)
	} else if c.BinaryPathName != `"`+program+`" run` || c.StartType != mgr.StartAutomatic || len(c.Dependencies) != 1 || c.Dependencies[0] != dnsClient {
		t.Errorf("%+v", c)
	}
	if got, err := s.RecoveryActions(); !wine() && (err != nil || !slices.Equal(got, recovery())) {
		t.Errorf("recovery: %+v, %v", got, err)
	}
	pid := func() uint32 {
		now, err := s.Query()
		if err != nil {
			t.Fatal(err)
		}
		return now.ProcessId
	}
	again := func(old uint32, within time.Duration) {
		t.Helper()
		if wine() {
			return // it starts nothing again
		}
		for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if now, err := s.Query(); err == nil && now.State == svc.Running && now.ProcessId != old {
				return
			}
		}
		t.Error("Windows did not start the service again")
	}
	first := pid()
	if err := terminate(first); err != nil {
		t.Fatal(err)
	}
	again(first, 10*time.Second)
	if err := stop(t.Context(), m, testService); err != nil {
		t.Errorf("stop: %v", err)
	}
	if err := stop(t.Context(), m, testService); err != nil {
		t.Errorf("stop a stopped one: %v", err)
	}
	time.Sleep(3 * time.Second)
	if now, err := s.Query(); err != nil || now.State != svc.Stopped {
		t.Errorf("after a stop: %+v, %v", now, err)
	}

	// Registered again by an installer that knows no recovery: the service sees to it.
	if !wine() {
		if err := errors.Join(s.ResetRecoveryActions(), s.Start()); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			got, err := s.RecoveryActions()
			if err == nil && slices.Equal(got, recovery()) {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("a service without a recovery stays so: %+v, %v", got, err)
			}
		}
		if err := stop(t.Context(), m, testService); err != nil {
			t.Fatal(err)
		}
	}

	mode("fails")
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	if err := await(t.Context(), s, svc.Stopped, 10*time.Second); err != nil && wine() {
		t.Errorf("an error did not end the service: %v", err)
	}
	mode("sick")
	if wine() {
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
	} else {
		again(0, 30*time.Second)
	}
	sick := pid()
	limit := desktop.WatchEvery*(desktop.WatchMisses+2) + 10*time.Second
	for end := time.Now().Add(limit); pid() == sick; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the watchdog did not end the service")
		}
	}

	mode("hangs")
	if err := stop(t.Context(), m, testService); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	if err := await(t.Context(), s, svc.Running, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := stop(t.Context(), m, testService); err != nil {
		t.Errorf("stop a service that hangs: %v", err)
	}
	if got, err := s.RecoveryActions(); !wine() && (err != nil || !slices.Equal(got, recovery())) {
		t.Errorf("the recovery is gone: %+v, %v", got, err)
	}
	if err := unregister(t.Context(), testService); err != nil {
		t.Errorf("unregister: %v", err)
	}
	if err := unregister(t.Context(), testService); err != nil {
		t.Errorf("unregister again: %v", err)
	}
	if err := register(t.Context(), testService+"2", filepath.Join(dir, "none.exe"), true); !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Errorf("the installer package registers its service itself: %v", err)
	}
}

func TestPackageOf(t *testing.T) {
	const code = "{6EABB5D0-AE17-4E08-9462-8205473B03A8}"
	root, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\kudurru-agent-test-package`, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for path := keyPackage; path != "."; path = filepath.Dir(path) {
			_ = registry.DeleteKey(root, path)
		}
		_ = root.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\kudurru-agent-test-package`)
	})
	if got := packageOf(root); got != "" {
		t.Errorf("no package: %q", got)
	}
	k, _, err := registry.CreateKey(root, keyPackage, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = k.Close() }()
	for value, want := range map[string]string{"": "", code: code, code + " /qn": "", "x": ""} {
		if err := k.SetStringValue("Product", value); err != nil {
			t.Fatal(err)
		}
		if got := packageOf(root); got != want {
			t.Errorf("%q: %q", value, got)
		}
	}
}
