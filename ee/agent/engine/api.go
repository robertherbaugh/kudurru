package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// apiRequest is one call of the agent API (5.9).
type apiRequest struct {
	method, path string
	secret       string // credential or token; empty for a browser enrollment
	format       int    // 0: the path has no format header
	etag         string
	body         any
}

// apiReply is an answer without an error body.
type apiReply struct {
	status int
	body   []byte
}

// apiError is an answer with a status of 400 and above. Its text is safe to log: it
// holds the key and never the message, which is the server's text.
type apiError struct {
	status     int
	key        deviceproto.ErrorKey
	message    string
	retryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.key == "" {
		return fmt.Sprintf("the agent API answered with status %d", e.status)
	}
	return fmt.Sprintf("the agent API answered with status %d %q", e.status, string(e.key))
}

// is reports whether err is the answer with this key.
func is(err error, key deviceproto.ErrorKey) bool {
	e := (*apiError)(nil)
	return errors.As(err, &e) && e.key == key
}

var errReply = errors.New("the answer of the server is not valid")

// call sends one request over this connection.
func (c *conn) call(ctx context.Context, r apiRequest) (*apiReply, error) {
	var body io.Reader
	if r.body != nil {
		b, err := deviceproto.Encode(r.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.target.API+r.path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", agentName)
	req.Header.Set("Accept", mediaJSON)
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	if r.format != 0 {
		req.Header.Set(deviceproto.HeaderFormat, strconv.Itoa(r.format))
	}
	if r.etag != "" {
		req.Header.Set("If-None-Match", strconv.Quote(r.etag))
	}
	if body != nil {
		req.Header.Set("Content-Type", mediaJSON)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, deviceproto.MaxReplyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > deviceproto.MaxReplyBytes {
		return nil, errReply
	}
	if resp.StatusCode >= 400 {
		e := &apiError{status: resp.StatusCode}
		if strings.HasPrefix(resp.Header.Get("Content-Type"), mediaJSON) {
			info := deviceproto.DecodeError(b)
			e.key, e.message = info.Key, info.Message
		}
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			e.retryAfter = time.Duration(min(n, 24*3600)) * time.Second
		}
		return nil, e
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		return nil, &statusError{resp.StatusCode} // the agent follows no redirect
	}
	return &apiReply{status: resp.StatusCode, body: b}, nil
}

// hello asks for instance and formats (5.9.1).
func (c *conn) hello(ctx context.Context, secret string) (deviceproto.Hello, error) {
	r, err := c.call(ctx, apiRequest{method: http.MethodGet, path: deviceproto.PathHello, secret: secret})
	if err != nil {
		return deviceproto.Hello{}, err
	}
	h, err := deviceproto.DecodeHello(r.body)
	if err != nil {
		return deviceproto.Hello{}, errReply
	}
	return h, nil
}

// The two outcomes of the version negotiation that need a person (5.4).
var (
	errAgentOld  = errors.New("this agent is too old for the server: update the agent")
	errServerOld = errors.New("the server is too old for this agent: update the server")
)

func negotiate(h deviceproto.Hello) (int, error) {
	n, outcome := deviceproto.Negotiate(deviceproto.FormatMin, deviceproto.FormatMax, h.ProtocolMin, h.Protocol)
	switch outcome {
	case deviceproto.AgentTooOld:
		return 0, errAgentOld
	case deviceproto.ServerTooOld:
		return 0, errServerOld
	default:
		return n, nil
	}
}

// formatted sends a request with the format header. After format_unsupported it asks
// GET /hello on the same endpoint, computes the format again and repeats the request
// once (5.4): a cluster can be in the middle of an upgrade.
func (c *conn) formatted(ctx context.Context, r apiRequest, instance string) (*apiReply, error) {
	if r.format == 0 {
		r.format = deviceproto.FormatMax
	}
	reply, err := c.call(ctx, r)
	if !is(err, deviceproto.ErrKeyFormatUnsupported) {
		return reply, err
	}
	h, herr := c.hello(ctx, r.secret)
	if herr != nil {
		return nil, herr
	}
	if h.Instance != instance {
		return nil, errWrongServer
	}
	n, nerr := negotiate(h)
	if nerr != nil {
		return nil, nerr
	}
	if n != r.format {
		r.etag = "" // it belongs to the other format
	}
	r.format = n
	return c.call(ctx, r)
}

// decided reports whether an answer is the server's last word, so that another endpoint
// need not be asked: everything but what a proxy or an overloaded node says.
func decided(err error) bool {
	e := (*apiError)(nil)
	if err == nil || errors.Is(err, errAgentOld) || errors.Is(err, errServerOld) {
		return true
	}
	return errors.As(err, &e) && e.key != "" && (e.status < 429 || e.key == deviceproto.ErrKeyReadOnly)
}

// anyEndpoint calls f with a connection to the agent API of each target in turn until
// one of them decides. present is the connection in use; it is taken for its endpoint
// when the agent API has the same origin. An endpoint that is not there must not hold up
// the others for long, so only when nobody decided are those that did not answer in time
// asked once more, with the patience for a slow line.
func (a *Agent) anyEndpoint(ctx context.Context, present *conn, targets []target, f func(context.Context, *conn) error) error {
	last, each := error(errNoEndpoint), addressTimeout
	if present != nil {
		targets = append([]target{present.target}, targets...)
		each = clamp(4*present.rtt, addressTimeout, patientTimeout)
	}
	var late []target
	for i, t := range targets {
		if slices.ContainsFunc(targets[:i], func(o target) bool { // the same way was tried already
			return o.API == t.API && o.Trust == t.Trust && slices.Equal(o.Addresses, t.Addresses) && slices.Equal(o.pins, t.pins)
		}) {
			continue
		}
		connected, err := a.atEndpoint(ctx, present, t, each, f)
		if decided(err) || ctx.Err() != nil {
			return err
		}
		if !connected && each < patientTimeout && endpointReason(err) == deviceproto.EndpointTimeout {
			late = append(late, t)
		}
		last = moreTelling(last, err)
	}
	for _, t := range late {
		_, err := a.atEndpoint(ctx, nil, t, patientTimeout, f)
		if decided(err) || ctx.Err() != nil {
			return err
		}
		last = moreTelling(last, err)
	}
	return last
}

// atEndpoint calls f with a connection to the agent API of one target. each is the time
// for connecting to one address of it.
func (a *Agent) atEndpoint(ctx context.Context, present *conn, t target, each time.Duration, f func(context.Context, *conn) error) (connected bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	if present != nil && present.target.API == t.API && deviceproto.SameOrigin(t.API, t.DNS) {
		if err := f(ctx, present); decided(err) || ctx.Err() != nil {
			return true, err
		}
		// The connection may just have been closed; a new one tells.
	}
	c, err := a.dial.endpoint(ctx, t, t.API, func(context.Context, *conn) error { return nil }, each, func(error) {})
	if err != nil {
		return false, err
	}
	defer c.Close()
	return true, f(ctx, c)
}

const apiTimeout = 10 * time.Second

// moreTelling prefers an answer over a failed connection.
func moreTelling(a, b error) error {
	if e := (*apiError)(nil); errors.As(a, &e) {
		return a
	}
	return b
}
