// Package ipc is the control protocol between the agent's service and the programs of
// the person at the machine: the command line and the status icon
// (dev-docs/device-agent.md 11.8).
//
// There are two endpoints, status and admin. The operating system decides who may open
// each of them, through the mode of a socket or the access list of a named pipe, and
// tells the service who the caller is; nothing in a message does. There is no localhost
// TCP port, because every web page could reach it.
//
// A connection carries one Request as one line of JSON and gets one Response as one
// line; OpWatch gets a line for every change until one side closes. Unknown fields are
// refused. No operation takes a path (11.10, rule 3): the command reads and writes
// files with the rights of whoever started it, and the bytes cross the endpoint.
package ipc

import (
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Limits of an endpoint.
const (
	// MaxLine is the longest line in either direction, in bytes.
	MaxLine = 64 << 10
	// Timeout is for reading the request and for writing each line.
	Timeout = 5 * time.Second
	// MaxConns is the number of open connections of an endpoint; MaxConnsPerUser keeps
	// one user from taking all of them (11.10, rule 11).
	MaxConns        = 16
	MaxConnsPerUser = 4
	// ChangesPerMinute is the number of requests of one user that change something.
	ChangesPerMinute = 10
)

// Op is the operation of a Request.
type Op string

// Operations of both endpoints; every local user may ask for them.
const (
	// OpStatus answers with Response.Status.
	OpStatus Op = "status"
	// OpWatch answers with Response.Status now and after every change.
	OpWatch Op = "watch"
	// OpPause pauses for Request.Minutes, at most Status.PauseMaxMinutes. It is refused
	// when that is 0, and needs Request.Code while Status.Protected.
	OpPause Op = "pause"
	// OpResume ends a pause.
	OpResume Op = "resume"
	// OpRetry tries all endpoints now.
	OpRetry Op = "retry"
	// OpPortal opens the window for a sign-in page, within the budget of 11.6.
	OpPortal Op = "portal"
	// OpDoctor answers with Response.Findings, without any secret.
	OpDoctor Op = "doctor"
)

// Operations of the admin endpoint only.
const (
	// OpEnroll enrolls with Request.Bundle.
	OpEnroll Op = "enroll"
	// OpLeave leaves the server and releases the system; it needs Request.Code while
	// Status.Protected.
	OpLeave Op = "leave"
	// OpStop ends the service, with the same rule for the code.
	OpStop Op = "stop"
	// OpBundle answers with the diagnosis bundle in Response.Data, as several
	// responses when it is longer than one line.
	OpBundle Op = "bundle"
	// OpTrace answers with a line for each query for Request.Minutes, at most 10. Names
	// go to the terminal and nowhere else.
	OpTrace Op = "trace"
)

// Admin reports whether the operation belongs to the admin endpoint only. An unknown
// operation does.
func (o Op) Admin() bool {
	switch o {
	case OpStatus, OpWatch, OpPause, OpResume, OpRetry, OpPortal, OpDoctor:
		return false
	default:
		return true
	}
}

// changes reports whether the operation counts for ChangesPerMinute.
func (o Op) changes() bool { return o != OpStatus && o != OpWatch }

// Request is one line to the service. A field that the operation does not use is empty.
type Request struct {
	Op      Op  `json:"op"`
	Minutes int `json:"minutes,omitempty"` // OpPause, OpTrace
	// Bundle is the enrollment link or the bare bundle (deviceproto.ParseBundle).
	Bundle string `json:"bundle,omitempty"`
	// Name is sent to the server instead of the host name (OpEnroll).
	Name string `json:"name,omitempty"`
	// Replace allows an enrollment at another server.
	Replace bool `json:"replace,omitempty"`
	// Code is the removal code of 5.12, as the person typed it.
	Code string `json:"code,omitempty"`
}

// Response is one line from the service.
type Response struct {
	OK bool `json:"ok"`
	// Error is a sentence for people and Code a stable word for programs; both are
	// empty when OK.
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`

	Status   *Status            `json:"status,omitempty"`
	Findings []platform.Finding `json:"findings,omitempty"`
	Data     []byte             `json:"data,omitempty"`
	// More says that another line follows (OpBundle, OpTrace, OpWatch).
	More bool `json:"more,omitempty"`
}

// State is the state of the agent (11.2).
type State string

// The states, in the order in which 11.2 decides them.
const (
	StateUnenrolled State = "unenrolled"
	StatePending    State = "pending"
	StateRevoked    State = "revoked"
	StatePaused     State = "paused"
	StateTrusted    State = "trusted"
	StateBypassed   State = "bypassed"
	StateProtected  State = "protected"
	StateStarting   State = "starting"
	StatePortal     State = "portal"
	StateBlocked    State = "blocked"
	StateDegraded   State = "degraded"
)

// Status is what every local user may see. It holds no query name, no network name and
// no credential. Text of the server is plain text without control characters and
// direction marks (11.10, rule 9).
type Status struct {
	State  State              `json:"state"`
	Reason deviceproto.Reason `json:"reason,omitempty"`
	// Message is the sentence of 11.3, ready to show.
	Message string `json:"message"`
	// Since is when the state began; Until is the end of a pause or of the window for a
	// sign-in page.
	Since time.Time `json:"since,omitzero"`
	Until time.Time `json:"until,omitzero"`

	Server   string `json:"server,omitempty"`   // name of the node in use
	Device   string `json:"device,omitempty"`   // name of this computer at the server
	Endpoint string `json:"endpoint,omitempty"` // URL in use
	// Notice is the text of the group, and Logging says what the server records about
	// this computer; the icon shows both.
	Notice  string              `json:"notice,omitempty"`
	Logging deviceproto.Logging `json:"logging,omitzero"`

	// PauseMaxMinutes is the longest pause that is allowed, the stricter of the group
	// and the managed policy; 0 forbids it.
	PauseMaxMinutes int `json:"pauseMaxMinutes"`
	// Protected says that pause, leave, stop and removal need the removal code.
	Protected bool `json:"protected,omitempty"`
	// HideIcon is the managed policy HideTray.
	HideIcon bool `json:"hideIcon,omitempty"`

	// SignInURL and SignInCode are set while a browser sign-in is outstanding. The URL
	// is https; the user's own process opens it after a click (11.10, rule 8).
	SignInURL  string `json:"signInURL,omitempty"`
	SignInCode string `json:"signInCode,omitempty"`

	// Enrolling is set while an enrollment has not ended, also while an older one is
	// still in use. EnrollError is the sentence with which the last one failed.
	Enrolling   bool   `json:"enrolling,omitempty"`
	EnrollError string `json:"enrollError,omitempty"`

	// Alert is the newest notification of 11.3. The service decides when one is due, at
	// most one per state and network in 10 minutes; a program shows it when Alert.ID is
	// another one than before.
	Alert *Alert `json:"alert,omitempty"`

	Version string `json:"version"` // of the service
}

// Alert is one notification.
type Alert struct {
	ID   uint64 `json:"id"`
	Text string `json:"text"`
}

// Words of Response.Code.
const (
	CodeInvalid       = "invalid"        // the request makes no sense
	CodeAdminRequired = "admin_required" // the operation belongs to the admin endpoint
	CodeBusy          = "busy"           // too many connections or changes
	CodeForbidden     = "forbidden"      // the group or the managed policy does not allow it
	CodeNotEnrolled   = "not_enrolled"   // there is no server
	CodeOtherServer   = "other_server"   // enrolled elsewhere, or a key that is not known; needs Request.Replace
	CodeAlready       = "already"        // OK: enrolled at this server, whose settings were fetched again
	CodeCodeNeeded    = "code_needed"    // the removal code is missing
	CodeCodeWrong     = "code_wrong"     // it is wrong
	CodeCodeLimited   = "code_limited"   // 5 wrong ones within an hour
	CodeInternal      = "internal"       // the service could not do it
)
