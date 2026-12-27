package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// damage replaces files of the agent with something that is no settings.
func (w *world) damage(names ...string) {
	w.t.Helper()
	for _, name := range names {
		path := filepath.Join(w.dir, name)
		if _, err := os.Stat(path); err != nil {
			w.t.Fatal(err) // a name that no file has would test nothing
		}
		w.must(os.WriteFile(path, []byte(`{"format":1,"poli`), 0o600))
	}
}

// TestOneDamagedFile: whichever single file of a closed group is damaged or gone while the
// server cannot be reached, the network's DNS answers nothing, the group's own settings stay
// in force, and the next start finds two whole files again.
func TestOneDamagedFile(t *testing.T) {
	spoil := map[string]func(*world, string){
		"damaged": func(w *world, name string) { w.damage(name) },
		"empty":   func(w *world, name string) { w.must(os.Truncate(filepath.Join(w.dir, name), 0)) },
		"gone":    func(w *world, name string) { w.must(os.Remove(filepath.Join(w.dir, name))) },
	}
	for how, f := range spoil {
		for _, name := range []string{"config.json", "config.good.json", "secret.bin", "secret.good.bin"} {
			t.Run(name+" "+how, func(t *testing.T) {
				inWorld(t, func(t *testing.T, w *world) {
					w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Protected = deviceproto.FailClosed, true })
					w.start()
					w.enroll()
					w.quit()
					w.net.Set(serverAddr, fake.Drop)
					f(w, name)
					w.start()
					s := w.until(20*time.Second, ipc.StateBlocked)
					if s.Reason != deviceproto.ReasonServerUnreachable || !s.Protected {
						t.Fatalf("status = %+v", s)
					}
					w.expect("a.example", "SERVFAIL")

					// The other file of the pair is the one that is damaged next.
					w.quit()
					other := strings.NewReplacer(".good.", ".", ".json", ".good.json", ".bin", ".good.bin").Replace(name)
					w.damage(other)
					w.start()
					w.until(20*time.Second, ipc.StateBlocked)
					w.expect("b.example", "SERVFAIL")

					w.net.Set(serverAddr, fake.Up)
					w.until(time.Minute, ipc.StateProtected)
					w.expect("c.example", "server")
				})
			})
		}
	}
}

// TestLostSettings: both files are damaged. Nobody knows whether the group is a closed one,
// so it counts as one, says why, keeps strict mode, and takes the settings from the server in
// the moment in which that can be reached.
func TestLostSettings(t *testing.T) {
	for _, mode := range []deviceproto.FailMode{deviceproto.FailClosed, deviceproto.FailOpen} {
		t.Run(string(mode), func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict = mode, true })
				w.start()
				w.enroll()
				w.eventually(time.Minute, "strict mode", func() bool { return w.machine.Settings()[fake.SettingStrict] == "on" })
				w.crash() // the settings of the machine stay, also in an open group
				w.net.Set(serverAddr, fake.Drop)
				w.damage("config.json", "config.good.json")
				w.start()
				s := w.until(20*time.Second, ipc.StateBlocked)
				if s.Reason != deviceproto.ReasonConfigUnsupported || !strings.Contains(s.Message, "damaged") {
					t.Fatalf("status = %+v", s)
				}
				for range 20 {
					w.expect("a.example", "SERVFAIL")
					if got := w.machine.Settings()[fake.SettingStrict]; got != "on" {
						t.Fatalf("strict mode is %q", got)
					}
					time.Sleep(time.Minute)
				}
				r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
				w.must(err)
				if !hasFinding(r.Findings, platform.FindingConfigLost) {
					t.Fatalf("findings = %+v", r.Findings)
				}

				before := w.server.Count("GET /config")
				w.net.Set(serverAddr, fake.Up)
				w.until(time.Minute, ipc.StateProtected)
				w.eventually(time.Second, "the settings", func() bool { return w.server.Count("GET /config") > before })
				w.net.Set(serverAddr, fake.Drop)
				_ = w.who("b.example")
				time.Sleep(20 * time.Second)
				want := map[deviceproto.FailMode]string{deviceproto.FailClosed: "SERVFAIL", deviceproto.FailOpen: "network"}[mode]
				w.expect("c.example", want)
			})
		})
	}
}

// TestLostSettingsAreFetchedAtOnce: the server is there, so nobody notices anything.
func TestLostSettingsAreFetchedAtOnce(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.quit()
		w.damage("config.json", "config.good.json")
		before := w.server.Count("GET /config")
		w.start()
		w.until(time.Second, ipc.StateProtected)
		w.expect("a.example", "server")
		w.eventually(time.Second, "the settings", func() bool { return w.server.Count("GET /config") > before })
		w.quit()
		for _, name := range []string{"config.json", "config.good.json"} {
			if b, err := os.ReadFile(filepath.Join(w.dir, name)); err != nil || !strings.Contains(string(b), `"endpoints"`) { //nolint:gosec // G304: a file of this test
				t.Fatalf("%s = %q, %v", name, b, err)
			}
		}
	})
}
