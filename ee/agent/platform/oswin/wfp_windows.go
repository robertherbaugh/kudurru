package oswin

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// sublayerID names the agent's own layer for the tools of Windows.
const sublayerID = "{6B0B263A-3123-4F85-817A-E1FBE1328CB0}"

// firewall holds the agent's filters. They end with the session, so with the process.
type firewall struct {
	mu      sync.Mutex
	session *wf.Session
	strict  []wf.RuleID // the filters of strict mode that are in force
	failed  bool        // strict mode was wanted and is not in force
}

var layers = map[layer]wf.LayerID{connect4: wf.LayerALEAuthConnectV4, connect6: wf.LayerALEAuthConnectV6, accept4: wf.LayerALEAuthRecvAcceptV4}

func sublayer() (wf.SublayerID, error) {
	id, err := windows.GUIDFromString(sublayerID)
	return wf.SublayerID(id), err
}

// set makes the filters as wanted. The caller learns which part failed: without the filters
// for the stub only a VPN that blocks other DNS is in the way.
func (f *firewall) set(strict bool) (stubErr, strictErr error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = false
	if !f.alive() {
		if err := f.open(); err != nil {
			f.failed = strict
			return err, err
		}
	}
	switch {
	case strict && f.strict == nil:
		ids, err := f.add(strictMode)
		if err != nil {
			f.failed = true
			return nil, err
		}
		f.strict = ids
	case !strict && f.strict != nil:
		tx, err := f.session.BeginTransaction()
		if err != nil {
			return nil, err
		}
		for _, id := range f.strict {
			if err := f.session.DeleteRule(id); err != nil {
				return nil, errors.Join(err, tx.Abort())
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		f.strict = nil
	}
	return nil, nil
}

// alive reports whether the filters are still there. They go when their service starts
// again.
func (f *firewall) alive() bool {
	if f.session == nil {
		return false
	}
	want, err := sublayer()
	if err != nil {
		return false
	}
	have, err := f.session.Sublayers()
	return err == nil && slices.ContainsFunc(have, func(s *wf.Sublayer) bool { return s.ID == want })
}

func (f *firewall) open() error {
	f.end()
	id, err := sublayer()
	if err != nil {
		return err
	}
	s, err := wf.New(&wf.Options{Name: "Kudurru Agent", Dynamic: true, TransactionStartTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("the filters of Windows are not available: %w", err)
	}
	f.session = s
	for try := 0; ; try++ {
		err = s.AddSublayer(&wf.Sublayer{ID: id, Name: "Kudurru Agent", Weight: 0xffff})
		// Windows may need a moment to clean up after a process that has just ended.
		if err == nil || !errors.Is(err, windows.Errno(windows.FWP_E_ALREADY_EXISTS)) || try == 10 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err == nil {
		_, err = f.add(reachStub)
	}
	if err != nil {
		f.end()
	}
	return err
}

// end takes all filters away.
func (f *firewall) end() {
	if f.session != nil {
		_ = f.session.Close()
	}
	f.session, f.strict = nil, nil
}

func (f *firewall) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.end()
	f.failed = false
}

// broken reports whether strict mode was wanted and is not in force.
func (f *firewall) broken() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

// add adds all filters or none.
func (f *firewall) add(filters []filter) ([]wf.RuleID, error) {
	sub, err := sublayer()
	if err != nil {
		return nil, err
	}
	tx, err := f.session.BeginTransaction()
	if err != nil {
		return nil, err
	}
	var ids []wf.RuleID
	for _, x := range filters {
		r, err := x.rule(sub)
		if err == nil {
			err = f.session.AddRule(r)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("filter %q: %w", x.Name, err), tx.Abort())
		}
		ids = append(ids, r.ID)
	}
	return ids, tx.Commit()
}

// rule turns a filter into one of Windows. Conditions on the same field are alternatives,
// all others have to hold together.
func (x filter) rule(sub wf.SublayerID) (*wf.Rule, error) {
	id, err := windows.GenerateGUID()
	if err != nil {
		return nil, err
	}
	r := &wf.Rule{ID: wf.RuleID(id), Name: x.Name, Layer: layers[x.Layer], Sublayer: sub, Weight: x.Weight, Action: wf.ActionBlock, HardAction: x.Hard}
	if x.Permit {
		r.Action = wf.ActionPermit
	}
	is := func(field wf.FieldID, value any) {
		r.Conditions = append(r.Conditions, &wf.Match{Field: field, Op: wf.MatchTypeEqual, Value: value})
	}
	is(wf.FieldIPProtocol, wf.IPProtoUDP)
	is(wf.FieldIPProtocol, wf.IPProtoTCP)
	for _, port := range x.RemotePorts {
		is(wf.FieldIPRemotePort, port)
	}
	if x.LocalPort != 0 {
		is(wf.FieldIPLocalPort, x.LocalPort)
	}
	if x.Remote.IsValid() {
		is(wf.FieldIPRemoteAddress, x.Remote)
	}
	if x.Local.IsValid() {
		is(wf.FieldIPLocalAddress, x.Local)
	}
	if !x.Agent {
		return r, nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	app, err := wf.AppID(self)
	if err != nil {
		return nil, fmt.Errorf("the program file: %w", err)
	}
	is(wf.FieldALEAppID, app)
	account, err := windows.SecurityDescriptorFromString("O:SYD:(A;;CC;;;SY)")
	if err != nil {
		return nil, err
	}
	is(wf.FieldALEUserID, account)
	return r, nil
}
