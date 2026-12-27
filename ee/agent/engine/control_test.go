package engine_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/engine"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestPause: within the limit, counted as a gap, and over in time.
func TestPause(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		if _, err := w.user(ipc.Request{Op: ipc.OpPause}); codeOf(err) != ipc.CodeNotEnrolled {
			t.Fatalf("err = %v", err)
		}
		w.enroll()
		r, err := w.user(ipc.Request{Op: ipc.OpPause, Minutes: 600}) // the group allows an hour
		w.must(err)
		if s := r.Status; s.State != ipc.StatePaused || time.Until(s.Until).Round(time.Second) != time.Hour || s.Alert != nil {
			t.Fatalf("status = %+v", s)
		}
		w.expect("a.example", "network")
		time.Sleep(61 * time.Minute)
		w.until(time.Second, ipc.StateProtected)
		w.expect("b.example", "server")
		w.eventually(time.Minute, "a gap", func() bool { _, gaps := w.tampered(); return hasGap(gaps, deviceproto.ReasonPausedByUser) })

		_, err = w.user(ipc.Request{Op: ipc.OpPause, Minutes: 5})
		w.must(err)
		_, err = w.user(ipc.Request{Op: ipc.OpResume})
		w.must(err)
		w.expect("c.example", "server")

		// The group forbids it, also one that runs.
		_, err = w.user(ipc.Request{Op: ipc.OpPause, Minutes: 60})
		w.must(err)
		w.policy(func(p *deviceproto.Policy) { p.MaxPauseSeconds = 0 })
		w.until(16*time.Minute, ipc.StateProtected)
		if _, err := w.user(ipc.Request{Op: ipc.OpPause}); codeOf(err) != ipc.CodeForbidden {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestPauseSurvives: a restart neither ends nor extends a pause, and a clock that is set
// back does not extend it.
func TestPauseSurvives(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		_, err := w.user(ipc.Request{Op: ipc.OpPause, Minutes: 30})
		w.must(err)
		time.Sleep(10 * time.Minute)
		w.restart()
		s := w.until(time.Second, ipc.StatePaused)
		if left := time.Until(s.Until).Round(time.Minute); left != 20*time.Minute {
			t.Fatalf("%v are left", left)
		}
		w.quit()

		// The clock goes back by a day, which is the same as files from tomorrow.
		st := store.New(w.dir)
		mem, _, err := st.State()
		w.must(err)
		mem.Heartbeat, mem.PausedUntil = mem.Heartbeat.Add(24*time.Hour), mem.PausedUntil.Add(24*time.Hour)
		w.must(st.SetState(mem))
		w.start()
		s = w.until(time.Second, ipc.StatePaused)
		if left := time.Until(s.Until).Round(time.Minute); left != 20*time.Minute {
			t.Fatalf("after the clock was set back %v are left", left)
		}
		w.until(21*time.Minute, ipc.StateProtected)
		w.eventually(time.Minute, "a word to the server", func() bool {
			kinds, _ := w.tampered()
			return strings.Contains(joined(kinds), string(deviceproto.TamperClockSetBack))
		})
	})
}

func joined(kinds []deviceproto.TamperKind) string {
	var out []string
	for _, k := range kinds {
		out = append(out, string(k))
	}
	return strings.Join(out, " ")
}

// TestManagedPolicyIsStricter: the stricter side wins, and no key loosens the group.
func TestManagedPolicyIsStricter(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		five, long, no := 5, 10000, false
		w.manage(store.Managed{MaxPauseMinutes: &five, HideTray: true})
		w.start()
		w.enroll()
		if s := w.agent.Status(); s.PauseMaxMinutes != 5 || !s.HideIcon {
			t.Fatalf("status = %+v", s)
		}
		w.manage(store.Managed{MaxPauseMinutes: &long})
		w.machine.PolicyChanged()
		w.wait(time.Second, "the group's limit", func(s ipc.Status) bool { return s.PauseMaxMinutes == 60 })
		w.manage(store.Managed{AllowPause: &no})
		w.machine.PolicyChanged()
		w.wait(time.Second, "no pause", func(s ipc.Status) bool { return s.PauseMaxMinutes == 0 })
		if _, err := w.user(ipc.Request{Op: ipc.OpPause}); codeOf(err) != ipc.CodeForbidden {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestStandardUser: nothing of the admin endpoint works for anybody else, whatever the
// request says (11.8).
func TestStandardUser(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		link := w.server.Link(w.server.Token(agenttest.TokenOptions{}))
		for _, r := range []ipc.Request{
			{Op: ipc.OpEnroll, Bundle: link, Replace: true}, {Op: ipc.OpLeave}, {Op: ipc.OpStop}, {Op: ipc.OpBundle}, {Op: ipc.OpTrace, Minutes: 1}, {Op: "unknown"},
		} {
			if _, err := w.user(r); codeOf(err) != ipc.CodeAdminRequired {
				t.Errorf("%s: err = %v", r.Op, err)
			}
		}
		for _, r := range []ipc.Request{{Op: ipc.OpStatus}, {Op: ipc.OpRetry}, {Op: ipc.OpResume}, {Op: ipc.OpDoctor}, {Op: ipc.OpPortal}} {
			if _, err := w.user(r); err != nil {
				t.Errorf("%s: %v", r.Op, err)
			}
		}
		if len(w.server.Devices()) != 1 || w.agent.Status().State != ipc.StateProtected {
			t.Fatal("something has changed")
		}
	})
}

// TestProtectedGroup: pause, leave and stop ask for the removal code, wrong ones are
// limited also over a restart, and the refusal is reported (5.12).
func TestProtectedGroup(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected, p.FailMode = true, deviceproto.FailClosed })
		w.start()
		w.enroll()
		code := w.server.RemovalCode(w.server.Devices()[0].ID)
		if !w.agent.Status().Protected {
			t.Fatal("the status does not say that a code is needed")
		}
		for _, op := range []ipc.Op{ipc.OpPause, ipc.OpLeave, ipc.OpStop} {
			if _, err := w.admin(ipc.Request{Op: op}); codeOf(err) != ipc.CodeCodeNeeded {
				t.Fatalf("%s: err = %v", op, err)
			}
		}
		for i := range 5 {
			if _, err := w.admin(ipc.Request{Op: ipc.OpLeave, Code: "AAAAA-AAAAA"}); codeOf(err) != ipc.CodeCodeWrong {
				t.Fatalf("try %d: err = %v", i+1, err)
			}
		}
		w.quit()
		w.machine.Reboot()
		w.start()
		if _, err := w.admin(ipc.Request{Op: ipc.OpStop, Code: code}); codeOf(err) != ipc.CodeCodeLimited {
			t.Fatalf("the sixth try: err = %v", err)
		}
		w.inUse(6*time.Minute, "a word to the server", func() bool {
			kinds, _ := w.tampered()
			return strings.Contains(joined(kinds), string(deviceproto.TamperUninstallRefused))
		})
		time.Sleep(time.Hour)
		_, err := w.user(ipc.Request{Op: ipc.OpPause, Code: strings.ToLower(strings.Replace(code, "-", " ", 1))})
		w.must(err)
		_, err = w.admin(ipc.Request{Op: ipc.OpStop, Code: code})
		w.must(err)
		<-w.ended
		w.untouched() // an asked-for stop opens the closed group
		w.start()
		w.until(10*time.Minute, ipc.StateProtected)
		time.Sleep(6 * time.Minute)
		if kinds, _ := w.tampered(); strings.Contains(joined(kinds), string(deviceproto.TamperServiceStopped)) {
			t.Fatal("a stop with the code was reported as tampering")
		}
	})
}

// TestPauseCodeIsNoLock: every local user may ask for a pause, and so guess at the code. His
// wrong ones do not keep an administrator with the right one from a removal.
func TestPauseCodeIsNoLock(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.start()
		w.enroll()
		code := w.server.RemovalCode(w.server.Devices()[0].ID)
		for i := range 6 {
			want := ipc.CodeCodeWrong
			if i == 5 {
				want = ipc.CodeCodeLimited
			}
			if _, err := w.user(ipc.Request{Op: ipc.OpPause, Code: "AAAAA-AAAAA"}); codeOf(err) != want {
				t.Fatalf("try %d: err = %v", i+1, err)
			}
		}
		if _, err := w.admin(ipc.Request{Op: ipc.OpLeave, Code: code}); err != nil {
			t.Fatalf("the administrator: %v", err)
		}
		w.untouched()
	})
}

// TestClockCorrected: the clock was a year ahead when somebody typed wrong codes. It is
// corrected while the agent does not run, and an hour later the code works again.
func TestClockCorrected(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.start()
		w.enroll()
		w.quit()
		st := store.New(w.dir)
		mem, _, err := st.State()
		w.must(err)
		ahead := time.Now().AddDate(1, 0, 0)
		mem.Heartbeat, mem.CodeTries = ahead, []time.Time{ahead, ahead, ahead, ahead, ahead}
		w.must(st.SetState(mem))
		w.start()
		code := w.server.RemovalCode(w.server.Devices()[0].ID)
		if _, err := w.admin(ipc.Request{Op: ipc.OpStop, Code: code}); codeOf(err) != ipc.CodeCodeLimited {
			t.Fatalf("err = %v", err)
		}
		time.Sleep(time.Hour + time.Minute)
		if _, err := w.admin(ipc.Request{Op: ipc.OpStop, Code: code}); err != nil {
			t.Fatalf("an hour later: %v", err)
		}
		<-w.ended
	})
}

// TestTamperReports: a killed process, a stopped service and changed DNS settings are
// told to the server; a power cut and an update are not tampering.
func TestTamperReports(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		reported := func(k deviceproto.TamperKind) int {
			kinds, _ := w.tampered()
			return strings.Count(joined(kinds), string(k))
		}
		w.crash()
		time.Sleep(10 * time.Minute)
		w.start()
		w.inUse(6*time.Minute, "a killed agent", func() bool { return reported(deviceproto.TamperAgentKilled) == 1 })
		_, gaps := w.tampered()
		if !hasGap(gaps, deviceproto.ReasonNotRunning) {
			t.Fatalf("gaps = %v", gaps)
		}

		w.crash()
		w.machine.Reboot()
		w.start()
		time.Sleep(2 * time.Minute)
		if n := reported(deviceproto.TamperAgentKilled); n != 1 {
			t.Fatalf("a power cut counts as a killed agent: %d", n)
		}

		w.quit() // the system's own service manager, and no reboot
		time.Sleep(time.Hour)
		w.start()
		w.inUse(6*time.Minute, "a stopped service", func() bool { return reported(deviceproto.TamperServiceStopped) == 1 })
		w.quit()
		w.machine.Reboot()
		w.start()
		time.Sleep(2 * time.Minute)
		if n := reported(deviceproto.TamperServiceStopped); n != 1 {
			t.Fatalf("a shutdown counts as a stopped service: %d", n)
		}

		w.machine.Change(fake.SettingDNS, "network")
		w.eventually(5*time.Second, "a repair", func() bool { return w.machine.Settings()[fake.SettingDNS] == stubAddr.String() })
		w.inUse(6*time.Minute, "changed settings", func() bool { return reported(deviceproto.TamperDNSSettingsChanged) == 1 })
	})
}

// TestNoSecretsAnywhere: a whole life with the log at debug. No query name, credential,
// token, link, removal code, query answer or network identity is in the log, in the
// diagnosis bundle, in a file or in what a user can ask for.
func TestNoSecretsAnywhere(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.start()
		w.machine.SetNetwork(network("identity-of-this-network"))
		link := w.enroll()
		w.expect("private-query.example", "server")
		w.net.Set(serverAddr, fake.Drop)
		w.expect("private-query2.example", "network")
		w.net.Set(serverAddr, fake.Up)
		w.server.Update("", func(d *agenttest.Device) { d.Rotate = true })
		time.Sleep(20 * time.Minute)
		_, _ = w.admin(ipc.Request{Op: ipc.OpLeave, Code: "WRONG-CODE7"})
		w.server.SetIntercept(func(rw http.ResponseWriter, _ *http.Request, _ http.Handler) { rw.WriteHeader(http.StatusBadGateway) })
		time.Sleep(20 * time.Minute)
		w.expect("private-query3.example", "network")

		secrets := map[string]string{
			"a query name": "private-query", "the link": link[len("kudurru-agent://enroll#"):][:60], "a wrong code": "CODE7",
			"the network's identity": "identity-of-this-network",
			"the removal code":       strings.ReplaceAll(w.server.RemovalCode(w.server.Devices()[0].ID), "-", ""),
			"any credential":         "kdd_", "any token": "kde_", "any bundle": "kdl1_", "the scheme": "kudurru-agent://",
		}
		for _, r := range w.server.Requests() {
			if s, ok := strings.CutPrefix(r.Authorization, "Bearer "); ok && len(s) > 20 {
				secrets["the secret "+s[4:16]] = s[17:]
			}
		}
		check := func(where string, b []byte) {
			t.Helper()
			for what, s := range secrets {
				if bytes.Contains(bytes.ToLower(b), []byte(strings.ToLower(s))) {
					t.Errorf("%s holds %s (%q)", where, what, s)
				}
			}
		}
		check("the log", w.log.Bytes())
		var zipped []byte
		w.must(w.agent.Handle(context.Background(), ipc.Caller{Admin: true}, ipc.Request{Op: ipc.OpBundle}, func(r ipc.Response) error {
			zipped = append(zipped, r.Data...)
			return nil
		}))
		z, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
		w.must(err)
		if len(z.File) != 6 {
			t.Fatalf("%d files", len(z.File))
		}
		for _, f := range z.File {
			r, err := f.Open()
			w.must(err)
			b, err := io.ReadAll(r)
			w.must(err)
			check("the bundle's "+f.Name, b)
			if strings.Contains(string(b), "v1$") {
				t.Errorf("%s holds the hash of the removal code", f.Name)
			}
			if len(b) == 0 {
				t.Errorf("%s is empty", f.Name)
			}
		}
		for _, op := range []ipc.Op{ipc.OpStatus, ipc.OpDoctor} {
			r, err := w.user(ipc.Request{Op: op})
			w.must(err)
			check("the answer to "+string(op), []byte(strings.Join(texts(r), "\n")))
		}
		delete(secrets, "the network's identity") // state.json may know it
		files, err := filepath.Glob(filepath.Join(w.dir, "*"))
		w.must(err)
		if len(files) < 3 {
			t.Fatalf("files = %v", files)
		}
		for _, f := range files {
			b, err := os.ReadFile(f) //nolint:gosec // G304: a file of this test
			w.must(err)
			check(filepath.Base(f), b)
		}
	})
}

// texts are all strings that a user gets.
func texts(r ipc.Response) []string {
	out := []string{r.Error}
	if s := r.Status; s != nil {
		out = append(out, s.Message, s.Server, s.Device, s.Notice, s.Endpoint, s.EnrollError, s.SignInCode, s.SignInURL, s.Logging.Notice)
		if s.Alert != nil {
			out = append(out, s.Alert.Text)
		}
	}
	for _, f := range r.Findings {
		out = append(out, f.Code, f.Message, f.Fix, f.Program)
	}
	return out
}

// TestForeignText: whatever a server, a network or another program puts into a text, no
// control character, terminal sequence or direction mark reaches a user (11.10, rule 9).
func TestForeignText(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		const evil = "a\x1b]0;title\x07b\x1b[31mc\u009b2Jd\u202ee\u2066f\x00g\rh\u200bi\x1b]8;;http://evil.example\x1b\\j"
		w.server.SetNode("dns1\u202e\x1b[2J")
		w.server.SetPolicy(func(_ *deviceproto.Policy, l *deviceproto.Logging) {
			l.Notice = "Line one\nline two " + "\u202e\x1b[31mred"
		})
		w.server.SetBrowser(true)
		w.start()
		_, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: w.server.Link(w.server.Token(agenttest.TokenOptions{})), Name: "PC " + evil})
		w.must(err)
		w.wait(time.Minute, "a server", func(s ipc.Status) bool { return s.Server != "" })
		w.machine.SetFindings(platform.Finding{Code: "x", Severity: platform.SeverityError, Message: evil, Fix: evil, Program: evil})
		w.machine.Hijack(evil)
		w.until(2*time.Minute, ipc.StateBypassed)
		clean := func() {
			t.Helper()
			for _, op := range []ipc.Op{ipc.OpStatus, ipc.OpDoctor} {
				r, err := w.user(ipc.Request{Op: op})
				w.must(err)
				for _, s := range texts(r) {
					for _, bad := range []string{"\x1b", "\x07", "\u202e", "\u2066", "\x00", "\r", "\u200b", "\u009b", "[31m", "title", "http://evil"} {
						if strings.Contains(s, bad) {
							t.Errorf("%s: %q holds %q", op, s, bad)
						}
					}
				}
			}
		}
		clean()
		if s := w.agent.Status(); s.Notice != "Line one\nline two red" || !strings.HasPrefix(s.Server, "dns1") {
			t.Errorf("notice %q, server %q", s.Notice, s.Server)
		}
		if !strings.Contains(w.agent.Status().Message, "abcdefg hij") {
			t.Errorf("message = %q", w.agent.Status().Message)
		}
	})
}

// TestTrace: names go to the administrator who asks, and to nobody else.
func TestTrace(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		if _, err := w.admin(ipc.Request{Op: ipc.OpTrace, Minutes: 11}); codeOf(err) != ipc.CodeInvalid {
			t.Fatalf("err = %v", err)
		}
		var lines []string
		done := make(chan error, 1)
		go func() {
			done <- w.agent.Handle(context.Background(), ipc.Caller{Admin: true}, ipc.Request{Op: ipc.OpTrace, Minutes: 1}, func(r ipc.Response) error {
				lines = append(lines, string(r.Data))
				return nil
			})
		}()
		time.Sleep(time.Second)
		w.expect("traced.example", "server")
		w.must(<-done)
		if all := strings.Join(lines, ""); !strings.Contains(all, "traced.example. A: server, NOERROR") {
			t.Fatalf("lines = %q", lines)
		}
		if bytes.Contains(w.log.Bytes(), []byte("traced")) {
			t.Fatal("the log holds the name")
		}
	})
}

// TestWatch: a line for each change, until the reader goes.
func TestWatch(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		ctx, cancel := context.WithCancel(context.Background())
		var states []ipc.State
		done := make(chan error, 1)
		go func() {
			done <- w.agent.Handle(ctx, ipc.Caller{}, ipc.Request{Op: ipc.OpWatch}, func(r ipc.Response) error {
				if n := len(states); n == 0 || states[n-1] != r.Status.State {
					states = append(states, r.Status.State)
				}
				return nil
			})
		}()
		w.enroll()
		time.Sleep(time.Second)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		if states[0] != ipc.StateUnenrolled || states[len(states)-1] != ipc.StateProtected {
			t.Fatalf("states = %v", states)
		}
	})
}

// command is an agent of a command that works without the service.
func (w *world) command(unattended bool) *engine.Agent {
	w.t.Helper()
	st := store.New(w.dir)
	o, err := w.machine.New(platform.Options{Journal: st.Journal()})
	w.must(err)
	w.t.Cleanup(func() { _ = o.Close() })
	st.SetSealer(o)
	a, err := engine.New(engine.Options{OS: o, Store: st, Version: "0.3.0", Unattended: unattended, Logger: slog.New(slog.NewTextHandler(w.log, nil))})
	w.must(err)
	return a
}

// TestUnattendedRemoval: a package is removed without the code, and the server hears of it
// (11.9).
func TestUnattendedRemoval(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Protected = deviceproto.FailClosed, true })
		w.start()
		w.enroll()
		w.quit()
		w.must(w.command(true).Remove(t.Context(), ""))
		w.untouched()
		if kinds, _ := w.tampered(); !slices.Equal(kinds, []deviceproto.TamperKind{deviceproto.TamperServiceStopped}) {
			t.Fatalf("the server knows %v", kinds)
		}
		if w.server.Count("DELETE /device") != 1 {
			t.Fatal("the server was not told")
		}
	})
}

// TestProtectedDeviceSaysGoodbye: with the code nothing was done against the agent, but the
// record stays at the server, and its last report must not be "protected".
func TestProtectedDeviceSaysGoodbye(t *testing.T) {
	for name, remove := range map[string]func(w *world, code string) error{
		"uninstall": func(w *world, code string) error {
			w.quit()
			return w.command(false).Remove(w.t.Context(), code)
		},
		"leave": func(w *world, code string) error {
			_, err := w.admin(ipc.Request{Op: ipc.OpLeave, Code: code})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.policy(func(p *deviceproto.Policy) { p.Protected = true })
				w.start()
				w.enroll()
				d := w.server.Devices()[0]
				w.must(remove(w, w.server.RemovalCode(d.ID)))
				left := w.server.Devices()
				if len(left) != 1 || len(left[0].Statuses) == 0 {
					t.Fatalf("%+v", left)
				}
				if last := left[0].Statuses[len(left[0].Statuses)-1]; last.Protection != deviceproto.ProtectionUnprotected || last.Reason != deviceproto.ReasonNotRunning {
					t.Errorf("the last report is %+v", last)
				}
				if kinds, _ := w.tampered(); len(kinds) != 0 {
					t.Errorf("tamper events %v", kinds)
				}
			})
		})
	}
}

// TestPrepare: an installer stores the link without using the network, and the service
// enrolls. An upgrade never touches an enrollment, unless it is told to.
func TestPrepare(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		if err := w.command(false).Prepare(t.Context(), "kdl1_nonsense", false, ""); codeOf(err) != ipc.CodeInvalid || strings.Contains(err.Error(), "nonsense") {
			t.Fatalf("err = %v", err)
		}
		w.must(w.command(false).Prepare(t.Context(), w.server.Link(w.server.Token(agenttest.TokenOptions{})), false, ""))
		if n := len(w.server.Requests()); n != 0 {
			t.Fatalf("the installer sent %d requests", n)
		}
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		w.quit()
		w.must(w.command(false).Prepare(t.Context(), w.server.Link(w.server.Token(agenttest.TokenOptions{})), false, ""))
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		if n := len(w.server.Devices()); n != 1 {
			t.Fatalf("an upgrade made %d devices", n)
		}
		w.quit()

		// Another server, from a protected group.
		w.start()
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.inUse(time.Minute, "the policy", func() bool { return w.agent.Status().Protected })
		w.quit()
		other := agenttest.New("https://203.0.113.20:8443/dns-query")
		other.SetInstance("another-server")
		l, err := w.net.Listen(at("203.0.113.20:8443"))
		w.must(err)
		defer other.Serve(l)()
		link := other.Link(other.Token(agenttest.TokenOptions{}))
		if err := w.command(false).Prepare(t.Context(), link, true, ""); codeOf(err) != ipc.CodeCodeNeeded {
			t.Fatalf("err = %v", err)
		}
		w.must(w.command(false).Prepare(t.Context(), link, true, w.server.RemovalCode(w.server.Devices()[0].ID)))
		w.start()
		w.wait(time.Minute, "the other server", func(s ipc.Status) bool { return strings.Contains(s.Endpoint, "203.0.113.20") })
	})
}

// TestPrepareOtherKey: an installer that may replace the enrollment asks for the removal
// code also when the link has the instance of the present server and another key.
func TestPrepareOtherKey(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.start()
		w.enroll()
		own, code := w.credential(), w.server.RemovalCode(w.server.Devices()[0].ID)
		w.quit()
		other := w.copycat("203.0.113.20:8443")
		link := other.Link(other.Token(agenttest.TokenOptions{}))
		if err := w.command(false).Prepare(t.Context(), link, true, ""); codeOf(err) != ipc.CodeCodeNeeded {
			t.Fatalf("err = %v", err)
		}
		w.must(w.command(false).Prepare(t.Context(), link, true, code))
		w.start()
		w.wait(time.Minute, "the other server", func(s ipc.Status) bool { return s.Message == "Protected by copycat." })
		for _, r := range other.Requests() {
			if strings.Contains(r.Authorization, own) {
				t.Fatal("the other server got the credential of this machine")
			}
		}
	})
}

// TestOfflineRemoval: without the service a command gives DNS back, tells the server and
// deletes everything; a protected group asks for the code there too.
func TestOfflineRemoval(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Protected = deviceproto.FailClosed, true })
		w.start()
		w.enroll()
		code := w.server.RemovalCode(w.server.Devices()[0].ID)
		w.quit()
		command := func() *engine.Agent { return w.command(false) }
		if err := command().Remove(t.Context(), ""); codeOf(err) != ipc.CodeCodeNeeded {
			t.Fatalf("err = %v", err)
		}
		w.must(command().Restore(t.Context(), code))
		w.untouched()
		w.must(command().Remove(t.Context(), code))
		if files, _ := filepath.Glob(filepath.Join(w.dir, "*")); len(files) != 0 {
			t.Fatalf("left behind: %v", files)
		}
		if w.server.Count("DELETE /device") != 1 {
			t.Fatal("the server was not told")
		}
	})
}

// TestCommandKeepsTheGap: a command works on the files while the service does not run. The
// time without the service is still told to the server from its beginning.
func TestCommandKeepsTheGap(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.start()
		w.enroll()
		w.quit()
		stopped := time.Now()
		time.Sleep(3 * time.Hour)
		if err := w.command(false).Allowed(t.Context(), "AAAAA-AAAAA"); codeOf(err) != ipc.CodeCodeWrong {
			t.Fatalf("err = %v", err)
		}
		time.Sleep(time.Minute)
		w.start()
		w.inUse(6*time.Minute, "the gap", func() bool {
			_, gaps := w.tampered()
			return slices.ContainsFunc(gaps, func(g deviceproto.Gap) bool {
				return g.Reason == deviceproto.ReasonNotRunning && !g.From.Time().After(stopped)
			})
		})
	})
}
