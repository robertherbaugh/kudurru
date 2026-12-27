package ipc

import (
	"encoding/json"
	"testing"
)

func TestOpAdmin(t *testing.T) {
	for op, admin := range map[Op]bool{
		OpStatus: false, OpWatch: false, OpPause: false, OpResume: false, OpRetry: false, OpPortal: false, OpDoctor: false,
		OpEnroll: true, OpLeave: true, OpStop: true, OpBundle: true, OpTrace: true, "": true, "Status": true,
	} {
		if op.Admin() != admin {
			t.Errorf("%q: admin %v", op, !admin)
		}
	}
}

func TestStatusLine(t *testing.T) {
	line, err := json.Marshal(Response{OK: true, Status: &Status{State: StateDegraded, Message: "m", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"ok":true,"status":{"state":"degraded","message":"m","pauseMaxMinutes":0,"version":"1"}}`
	if string(line) != want {
		t.Errorf("got  %s\nwant %s", line, want)
	}
}
