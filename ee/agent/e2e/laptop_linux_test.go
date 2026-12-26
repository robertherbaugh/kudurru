package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/packaging/linux"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Where the agent lives on Linux (dev-docs/device-agent.md 11.8 and 13).
const (
	agentState   = "/var/lib/kudurru-agent"
	agentProgram = "/opt/kudurru-agent/bin/kudurru-agent"
	agentScript  = "/usr/lib/kudurru-agent/restore-dns.sh"
	resolvConf   = "/etc/resolv.conf"
)

// supervisor does what systemd does with the unit; systemd is not process 1 here.
type supervisor struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	off   bool
	log   bytes.Buffer
	ended chan struct{}
}

func (s *supervisor) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Write(p)
}

func (s *supervisor) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.String()
}

func (s *supervisor) start(program string) {
	s.off, s.ended = false, make(chan struct{})
	go func() {
		defer close(s.ended)
		for {
			s.mu.Lock()
			if s.off {
				s.mu.Unlock()
				return
			}
			c := exec.CommandContext(context.Background(), program, "run") //nolint:gosec // G204: the agent
			c.Env, c.Stdout, c.Stderr = []string{}, s, s
			err := c.Start()
			s.cmd = c
			s.mu.Unlock()
			if err == nil {
				err = c.Wait()
			}
			_, _ = fmt.Fprintf(s, "ended: %v\n", err)
			out, _ := exec.CommandContext(context.Background(), agentScript).CombinedOutput()
			_, _ = s.Write(out)
			time.Sleep(time.Second)
		}
	}()
}

func (s *supervisor) disable() { s.mu.Lock(); s.off = true; s.mu.Unlock() }

func (s *supervisor) stop() {
	s.mu.Lock()
	s.off = true
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(s.cmd.Process.Pid, syscall.SIGTERM)
	}
	s.mu.Unlock()
	<-s.ended
}

// install puts the agent on the laptop and starts its service.
func (w *world) install() {
	w.t.Helper()
	out, code := w.run("", w.program, "install")
	if code == 0 || !strings.Contains(out, "systemd does not run here") || !exists(agentProgram) {
		w.t.Fatalf("exit %d: %s", code, out)
	}
	w.check(os.MkdirAll(filepath.Dir(agentScript), 0o755))           //nolint:gosec // G301: of the system
	w.check(os.WriteFile(agentScript, []byte(linux.Restore), 0o755)) //nolint:gosec // G306: a program
	w.agent = &supervisor{}
	w.agent.start(agentProgram)
	w.whole.Cleanup(func() {
		w.agent.stop()
		if w.whole.Failed() {
			w.whole.Logf("agent:\n%s", tail(w.agent.text(), 12000))
		}
	})
	w.until(30*time.Second, ipc.StateUnenrolled)
}

// restart is an ordinary restart of the service.
// wipe makes the agent forget everything, as a new installation of the system does.
func (w *world) wipe() {
	w.t.Helper()
	w.agent.stop()
	w.check(os.RemoveAll(agentState))
	w.agent.start(agentProgram)
	w.until(30*time.Second, ipc.StateUnenrolled)
	w.through(viaNetwork)
}

func (w *world) restart() {
	w.t.Helper()
	w.agent.stop()
	w.agent.start(agentProgram)
}

func tail(text string, n int) string { return text[max(0, len(text)-n):] }

func (w *world) agentLog() string {
	if w.agent == nil {
		return ""
	}
	return tail(w.agent.text(), 5000)
}

func (w *world) status() (ipc.Status, error) {
	ctx, cancel := context.WithTimeout(w.t.Context(), 5*time.Second)
	defer cancel()
	c, err := ipc.Dial(ctx, false)
	if err != nil {
		return ipc.Status{}, err
	}
	a, err := ipc.Do(ctx, c, ipc.Request{Op: ipc.OpStatus})
	if err != nil || a.Status == nil {
		return ipc.Status{}, errors.Join(errors.New("no status"), err)
	}
	return *a.Status, nil
}

// until waits for a state and returns how long that took.
func (w *world) until(limit time.Duration, want ipc.State) time.Duration {
	w.t.Helper()
	var s ipc.Status
	var err error
	at := time.Now()
	for time.Since(at) < limit {
		if s, err = w.status(); err == nil && s.State == want {
			return time.Since(at)
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.t.Fatalf("not %s after %s: %+v, %v\n%s", want, limit, s, err, w.agentLog())
	return 0
}

// enroll hands the link to the command as the dashboard's line for Linux does.
func (w *world) enroll(link string, more ...string) (string, int) {
	w.t.Helper()
	w.secret(link)
	return w.run(link, agentProgram, append([]string{"enroll", "--yes", "-"}, more...)...)
}

// connect enrolls and waits for protection.
func (w *world) connect(link string, more ...string) {
	w.t.Helper()
	if out, code := w.enroll(link, more...); code != 0 {
		w.t.Fatalf("enroll: exit %d\n%s\n%s", code, out, w.agentLog())
	}
	w.until(30*time.Second, ipc.StateProtected)
	w.through(viaServer)
	w.credential()
}

// credential reads the secret of the laptop, which nothing else may hold.
func (w *world) credential() store.Identity {
	w.t.Helper()
	s := store.New(agentState)
	s.SetSealer(plain{}) // on Linux the mode of the file protects it
	id, err := s.Identity()
	w.check(err)
	if id == nil || len(id.Credential) != 60 {
		w.t.Fatalf("the agent has no credential in %s", agentState)
	}
	w.secrets = append(w.secrets, id.Credential, id.Credential[17:])
	return *id
}

type plain struct{}

func (plain) Seal(b []byte) ([]byte, error) { return b, nil }
func (plain) Open(b []byte) ([]byte, error) { return b, nil }

// config reports whether the settings that the agent has stored hold a text.
func (w *world) config(text string) bool {
	b, _ := os.ReadFile(agentState + "/config.json")
	return bytes.Contains(b, []byte(text))
}

// linkToken is the enrollment token in a link.
func linkToken(link string) string {
	b, err := deviceproto.ParseBundle(link)
	if err != nil {
		panic(err) // the server made it
	}
	return b.Token
}

// secret remembers the secret part of a link or a token.
func (w *world) secret(link string) {
	if at := strings.LastIndex(link, "kdl1_"); at >= 0 {
		w.secrets = append(w.secrets, link[at+5:])
	}
}

// remove uninstalls the agent and compares the DNS settings with those before.
func (w *world) remove(args ...string) {
	w.t.Helper()
	w.agent.disable()
	w.t.Log(w.must("", agentProgram, append([]string{"uninstall"}, args...)...))
	var after string
	for range 20 { // systemd-resolved hears of links a moment later
		if after = w.picture(); after == w.before {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if after != w.before {
		w.t.Fatalf("after the removal the DNS settings differ.\nbefore:\n%s\nafter:\n%s", w.before, after)
	}
	w.through(viaNetwork)
	for _, dir := range []string{agentState, filepath.Dir(filepath.Dir(agentProgram))} {
		if exists(dir) {
			w.t.Errorf("files of the agent are left:\n%s", w.sh("find "+dir+" -ls"))
		}
	}
}

// noSecrets looks for the secrets in everything that the server and the agent wrote, except
// the state of the agent, which only root can read (gate DG4).
func (w *world) noSecrets(more map[string]string) {
	w.t.Helper()
	places := map[string]string{"the log of the agent": w.agent.text()}
	for k, v := range more {
		places[k] = v
	}
	for _, n := range w.nodes {
		places["the log of "+n.name] = n.log.String()
		if _, err := os.Stat(n.data()); errors.Is(err, os.ErrNotExist) {
			continue // an edge
		}
		w.check(filepath.WalkDir(n.data(), func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			if d.Name() == "license.key" {
				return nil // where PUT /license puts the key; only the node can read it
			}
			b, err := os.ReadFile(path) //nolint:gosec // G304: a file of the node of this test
			places[path] = string(b)
			return err
		}))
	}
	if len(w.secrets) < 4 {
		w.t.Fatal("this test knows too few secrets")
	}
	for name, text := range places {
		for _, s := range w.secrets {
			if strings.Contains(text, s) {
				w.t.Errorf("%s holds a secret that begins with %q", name, s[:8])
			}
		}
	}
	w.t.Logf("%d places hold none of %d secrets", len(places), len(w.secrets))
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }
