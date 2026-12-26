package devices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// AgentCommand is one change that a machine asks for through the agent API; exactly
// one field is set. The handler verifies the request as far as this node can and makes
// a command of it. A primary, a standalone node and a Kubernetes replica run it
// themselves. A follower sends it as JSON to the primary, as the payload of the member
// command devices.agent (dev-docs/device-agent.md 8.5), and the primary runs it with
// Service.RunAgent in the transaction of that command.
//
// It holds digests and no secret: neither the token, the credential nor the code of a
// browser enrollment.
type AgentCommand struct {
	Enroll *EnrollCommand `json:"enroll,omitempty"`
	Rotate *RotateCommand `json:"rotate,omitempty"`
	Leave  *LeaveCommand  `json:"leave,omitempty"`
}

// Validate checks that exactly one command is set and the form of all its fields. The
// primary calls it before anything else, because the payload comes from another node.
func (c AgentCommand) Validate() error {
	set := 0
	var err error
	if e := c.Enroll; e != nil {
		set++
		err = errors.Join(e.Request.Validate(), e.proof())
	}
	if r := c.Rotate; r != nil {
		set++
		err = errors.Join(err, r.New.Validate(), r.Credential.validate())
	}
	if l := c.Leave; l != nil {
		set++
		err = errors.Join(err, l.Credential.validate())
	}
	if set != 1 {
		return errors.New("devices: an agent command holds exactly one of enroll, rotate and leave")
	}
	if err != nil {
		return fmt.Errorf("devices: agent command: %w", err)
	}
	return nil
}

func (p Proof) validate() error {
	if _, ok := devicecred.ParseDigest(p.SHA256); !ok || !devicecred.ValidID(p.ID) {
		return errors.New("malformed proof")
	}
	return nil
}

// proof checks that the command has a token or a code, as its request says.
func (c *EnrollCommand) proof() error {
	switch c.Request.Activation {
	case deviceproto.ActivationToken:
		if c.Token != nil && c.CodeSHA256 == "" {
			return c.Token.validate()
		}
	case deviceproto.ActivationBrowser:
		if _, ok := devicecred.ParseDigest(c.CodeSHA256); ok && c.Token == nil {
			return nil
		}
	}
	return errors.New("the proof does not belong to the kind of activation")
}

// Proof is the credential or token that the machine presented: its ID and the digest
// of the complete string. RunAgent compares the digest with the stored one in constant
// time.
type Proof struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

// EnrollCommand is POST /enroll (5.9.2).
type EnrollCommand struct {
	// Token is the enrollment token; nil for a browser enrollment.
	Token *Proof `json:"token,omitempty"`
	// CodeSHA256 is deviceproto.ActivationDigest of the code that the handler made for
	// a browser enrollment; empty with a token.
	CodeSHA256 string `json:"codeSHA256,omitempty"`
	// Format is the number of the header Kudurru-Agent-Format; the config in the
	// result has this format.
	Format int `json:"format"`
	// Request is the body, validated.
	Request deviceproto.EnrollRequest `json:"request"`
	// Source is the address of the machine, for the audit event and the page that
	// confirms a code.
	Source netip.Addr `json:"source"`
}

// RotateCommand is POST /rotate (5.9.5).
type RotateCommand struct {
	Credential Proof                     `json:"credential"` // the presented one
	Format     int                       `json:"format"`
	New        deviceproto.NewCredential `json:"new"`
}

// LeaveCommand is DELETE /device (5.9.6).
type LeaveCommand struct {
	Credential Proof `json:"credential"`
}

// AgentResult is the outcome of an AgentCommand in the terms of the agent API. A
// refusal is a result and not an error, because a refused command can have an effect
// that has to be committed (its audit event) and because it travels back to a
// follower.
type AgentResult struct {
	// Status is 200, 201 or 204, or the status of Error.
	Status int `json:"status"`
	// Error is the refusal, else nil. Its message is safe for a machine that is not
	// signed in: 402 has deviceproto.LicenseMessage and no number.
	Error *deviceproto.ErrorInfo `json:"error,omitempty"`
	// RetryAfter is the header Retry-After in seconds; 0 sends none.
	RetryAfter int `json:"retryAfter,omitempty"`
	// Device answers an enrollment. Its ID differs from the one of the credential for
	// a token that names an existing device.
	Device *deviceproto.EnrolledDevice `json:"device,omitempty"`
	// CodeExpiresAt is set for a browser enrollment that waits for its code.
	CodeExpiresAt *deviceproto.Time `json:"codeExpiresAt,omitempty"`
	// Config answers a rotation, and an enrollment whose device is active.
	Config *deviceproto.Config `json:"config,omitempty"`
	// Changed is false when the command wrote nothing at all, not even an audit event.
	// Whoever owns the transaction then takes it back instead of committing it, so that
	// a repeated or a refused request costs no commit and no publication.
	Changed bool `json:"-"`
}

// RunAgent runs one command of an agent in tx, with the checks and in the order of
// dev-docs/device-agent.md 5.9.2, 5.9.5 and 5.9.6. It trusts nothing that another node
// checked: digest, state, uses, limits and license are looked at again in tx. The same
// command again gives the same answer and takes neither a seat nor a use twice.
//
// An error means that nothing may be committed. The caller owns tx: the handler, through
// Options.Runner with an empty Command, on a node that can write, and the member command
// devices.agent on the primary for a follower.
func (s *Service) RunAgent(ctx context.Context, tx Tx, command AgentCommand) (AgentResult, error) {
	if err := command.Validate(); err != nil {
		return AgentResult{}, err
	}
	w, err := s.begin(ctx, tx)
	if err != nil {
		return AgentResult{}, err
	}
	if !w.cfg.Devices.Enabled {
		return refusal(deviceproto.ErrKeyUnavailable), nil
	}
	if err := w.loadDevices(ctx); err != nil {
		return AgentResult{}, err
	}
	var out AgentResult
	switch {
	case command.Enroll != nil:
		out, err = w.enroll(ctx, command.Enroll)
	case command.Rotate != nil:
		out, err = w.rotate(ctx, command.Rotate)
	default:
		out, err = w.leave(ctx, command.Leave)
	}
	if errors.Is(err, errNoConfig) && !w.changed {
		s.opts.Logger.ErrorContext(ctx, "an agent cannot be answered: devices.endpoints gives no usable config", "error", err)
		return refusal(deviceproto.ErrKeyUnavailable), nil
	}
	if err != nil {
		return AgentResult{}, err
	}
	out.Changed = w.changed
	return out, nil
}

// HandlerOptions configures the agent API.
type HandlerOptions struct {
	// Service is required.
	Service *Service
	// Node is the name of this node in GET /hello.
	Node string
	// ClientAddr returns the address of the client of a request behind the trusted
	// proxies, as the API server does it; nil takes that of the connection.
	ClientAddr func(*http.Request) netip.Addr
	// Forward sends a command to the primary when this node is a follower, waits until
	// this node has pulled the result, and reports handled; the pull is what makes the
	// first query of a new laptop to this node succeed. handled is false on every other
	// node, which then runs the command with its own Runner. The error is an *api.Error
	// with 503 and the key unavailable or completion_unknown. nil forwards nothing.
	Forward func(ctx context.Context, command AgentCommand) (result AgentResult, handled bool, err error)
	// ReadOnly is true on a node with file-managed objects: enroll, rotate and device
	// answer 503 read_only, and the config never asks for a rotation.
	ReadOnly bool
	// Seen notes a verified request in the status registry of this node, and Report
	// stores a status report (devicestatus.Registry); both are required.
	Seen   func(deviceID string, from netip.Addr)
	Report func(deviceID string, report deviceproto.Status)
}
