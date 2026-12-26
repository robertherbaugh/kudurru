package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Times of the steering and its proof (11.7).
const (
	steerRetry    = 30 * time.Second
	steerAgain    = 5 * time.Minute // a look at the settings although nothing was reported
	probeEvery    = time.Minute
	probeTimeout  = 2 * time.Second
	probeSpacing  = time.Second
	repairsAtMost = 5
	repairWindow  = 10 * time.Minute
)

var (
	errJournal   = errors.New("the journal of system changes cannot be read")
	errCrashLoop = errors.New("the agent stopped 5 times within 3 minutes")
)

// steerLoop is the only caller of Steer and Release while the agent runs.
func (a *Agent) steerLoop(ctx context.Context) {
	for {
		t := time.NewTimer(a.steer(ctx))
		a.mu.Lock()
		close(a.settled)
		a.settled = make(chan struct{})
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.steerWake:
			t.Stop()
		case <-t.C:
		}
	}
}

// steer brings the system to what the core wants and returns when to look again.
func (a *Agent) steer(ctx context.Context) time.Duration {
	journal := a.journal()
	now := time.Now()
	a.mu.Lock()
	hold, lost := !over(now, a.steerHold), journal.Err() != nil
	want := a.decision.Steer && a.id != nil && a.id.Proven && !hold && !lost
	target := platform.Target{Sticky: a.closed(), KeepSuffix: a.plan.Load().KeepSuffix(), Strict: a.cfg != nil && a.cfg.Policy.Strict || a.configLost() && a.mem.Strict}
	was, listening, flush := a.attached, a.stubStop != nil, a.flush
	a.flush = false
	a.mu.Unlock()

	if lost {
		// Nobody knows what to undo at the moment, so nothing more is changed. But the system may
		// still ask the stub, and without an answer there the machine would have no DNS at all.
		var err error
		if !listening {
			err = a.listen(ctx)
			a.logError("the agent cannot listen on port 53", err)
		}
		a.change(func() { a.steerErr, a.listenFail = errJournal, err != nil })
		return steerRetry
	}
	if !want {
		err := a.release(ctx)
		a.change(func() {
			switch {
			case hold:
				a.steerErr = errCrashLoop
			default:
				a.steerErr = nil
			}
		})
		if err != nil {
			a.log.Error("the DNS settings of the system could not be restored completely", "error", err)
			return steerRetry
		}
		return steerAgain
	}
	if !listening {
		if err := a.listen(ctx); err != nil {
			a.log.Error("the agent cannot listen on port 53", "error", err)
			a.blame(ctx)
			a.change(func() { a.listenFail = true })
			return steerRetry
		}
	}
	a.mu.Lock()
	target.Stub = a.stubAt
	a.mu.Unlock()
	err := a.os.Steer(ctx, target)
	strict := deviceproto.StrictOff
	switch {
	case target.Strict && errors.Is(err, platform.ErrStrict):
		a.log.Warn("strict mode could not be set up", "error", err)
		strict, err = deviceproto.StrictFailed, nil
	case target.Strict && err == nil:
		strict = deviceproto.StrictActive
	}
	if err != nil {
		if ctx.Err() == nil {
			a.log.Error("DNS could not be steered to the agent", "error", err)
			a.blame(ctx)
		}
		a.change(func() { a.steerErr, a.listenFail = err, false })
		return steerRetry
	}
	a.change(func() {
		a.attached, a.steerErr, a.strict, a.listenFail = true, nil, strict, false
		if a.mem.Strict != target.Strict {
			a.mem.Strict = target.Strict
			a.save()
		}
	})
	if !was || flush {
		if err := a.os.Flush(ctx); err != nil {
			a.log.Debug("the DNS cache of the system could not be emptied", "error", err)
		}
	}
	if !was {
		a.log.Info("DNS is steered to the agent", "address", target.Stub.String())
		signal(a.probeWake)
	}
	return steerAgain
}

// journal returns the list of changes to this system. A damaged one is set aside, because it
// would keep the agent from ever steering, and from restoring the system, until somebody
// repairs it by hand. The adapter finds the agent's changes by their names, too; what is lost
// is what other settings were before, where no second copy of them exists.
func (a *Agent) journal() *store.Journal {
	j := a.store.Journal()
	if damaged, err := j.SetAside(); damaged || err != nil {
		a.log.Error("the journal of system changes is damaged; the agent begins a new one", "error", err)
		a.looked = false // release has to look for changes without an entry
	}
	return j
}

// release undoes the steering and then stops listening.
func (a *Agent) release(ctx context.Context) error {
	if a.store.Journal().Err() != nil {
		return nil // it is not known what to undo; steer says so
	}
	// Without an entry once per process: somebody may have deleted the state folder of an
	// agent that steered, and the adapter finds what is left of that.
	if steered := len(a.store.Journal().Entries()) > 0; steered || !a.looked {
		if err := a.os.Release(ctx); err != nil {
			return err
		}
		a.looked = true
		if steered {
			a.logError("the DNS cache of the system could not be emptied", a.os.Flush(ctx))
			a.log.Info("the DNS settings of the system are as they were before")
		}
	}
	var stop func()
	a.change(func() {
		a.attached, a.proven, a.strict = false, false, deviceproto.StrictOff
		a.bypassed, a.bypassWhy, a.owner = false, "", ""
		stop, a.stubStop = a.stubStop, nil
	})
	if stop != nil {
		stop()
	}
	return nil
}

// listen opens the address of the last time or the first one that is free (11.4) and
// answers there until stubStop. An address that is taken may answer with whatever its
// owner likes. So the system stops asking there before the agent takes another one, and
// in a closed group too when none is free (section 12).
func (a *Agent) listen(ctx context.Context) error {
	a.mu.Lock()
	last := a.mem.Stub
	a.mu.Unlock()
	addrs := stubAddresses(a.opts.GOOS)
	if i := slices.Index(addrs, last); i > 0 {
		addrs = slices.Insert(slices.Delete(addrs, i, i+1), 0, last)
	}
	if a.store.Journal().Err() != nil {
		addrs = addrs[:1] // the system cannot be told about another one
	}
	var errs []error
	for _, at := range addrs {
		pc, l, err := a.os.Listen(ctx, at)
		if err != nil {
			errs = append(errs, err)
			if err := a.release(ctx); err != nil {
				return errors.Join(append(errs, err)...)
			}
			continue
		}
		serving, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		a.change(func() {
			a.stubAt = at
			a.stubStop = func() { cancel(); <-done }
			if a.mem.Stub != at {
				a.mem.Stub = at
				a.save()
			}
		})
		go func() {
			defer close(done)
			if err := a.stub.Serve(serving, pc, l); serving.Err() == nil {
				a.log.Error("the agent has stopped listening", "address", at.String(), "error", err)
				a.change(func() { a.stubStop = nil })
				signal(a.steerWake)
			}
		}()
		return nil
	}
	return errors.Join(errs...)
}

// blame asks the system who handles DNS instead of the agent.
func (a *Agent) blame(ctx context.Context) {
	owner, why := "", deviceproto.ReasonNone
	for _, f := range a.os.Findings(ctx) {
		switch f.Code {
		case platform.FindingPort53Busy, platform.FindingNRPTForeignCatchall, platform.FindingResolvconfFight, platform.FindingNetworkdDomains, platform.FindingVPNCatchall:
		case platform.FindingLoopbackBlocked:
			why = deviceproto.ReasonLoopbackBlocked
		default:
			continue
		}
		if owner == "" {
			owner = f.Program
		}
	}
	a.change(func() { a.owner, a.bypassWhy = owner, why })
}

// repair asks for another Steer, at most 5 times within 10 minutes: two programs that
// fight over the settings would keep the machine busy. Agent.mu is held.
func (a *Agent) repair(now time.Time) bool {
	a.repairs = slices.DeleteFunc(a.repairs, func(at time.Time) bool { return now.Sub(at) >= repairWindow })
	if len(a.repairs) >= repairsAtMost {
		return false // steerLoop looks again every 5 minutes
	}
	a.repairs = append(a.repairs, now)
	signal(a.steerWake)
	return true
}

// probeLoop finds out whether the system's queries arrive at the stub.
func (a *Agent) probeLoop(ctx context.Context) {
	for {
		t := time.NewTimer(probeEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.probeWake:
			t.Stop()
		case <-t.C:
		}
		a.prove(ctx)
	}
}

func (a *Agent) prove(ctx context.Context) {
	steered := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.attached
	}
	// A new setting needs a moment on some systems, so the first miss does not count.
	for try, pause := range []time.Duration{0, probeSpacing, 2 * probeSpacing} {
		if !wait(ctx, pause) || !steered() {
			return
		}
		if a.arrives(ctx) {
			a.change(func() {
				a.proven, a.bypassed = true, false
				if a.steerErr == nil { // else steer knows who is in the way, and that has not changed
					a.bypassWhy, a.owner = "", ""
				}
			})
			return
		}
		if try == 1 {
			a.mu.Lock()
			again := a.repair(time.Now())
			a.mu.Unlock()
			if !again {
				break
			}
		}
	}
	if ctx.Err() != nil || !steered() {
		return
	}
	a.blame(ctx)
	a.change(func() {
		if !a.bypassed {
			a.log.Warn("queries of this machine do not arrive at the agent", "program", a.owner)
		}
		a.proven, a.bypassed = false, true
	})
}

// arrives asks the resolver of the system for a random name of the probe zone and
// watches the stub. The answer itself says nothing: anybody could give one.
func (a *Agent) arrives(ctx context.Context) bool {
	var b [8]byte
	_, _ = rand.Read(b[:])
	name := hex.EncodeToString(b[:]) + "." + stub.ProbeZone + "."
	arrived, forget := a.stub.Expect(name)
	defer forget()
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.opts.Lookup(ctx, name)
	}()
	defer func() { <-done }()
	select {
	case <-arrived:
		cancel()
		return true
	case <-ctx.Done():
		return false
	}
}
