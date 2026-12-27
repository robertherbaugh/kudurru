package devices

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// unknownTokensPerMinute bounds, for the whole node, the commands with a token that
// this node does not know. They have to run, because a token that the primary has just
// made may not have arrived here, and each of them opens a writer transaction.
const unknownTokensPerMinute = 30

// browserStartsPerMinute bounds, for the whole node, the starts of a browser
// enrollment. It needs no secret, each start opens a writer transaction and most of
// them commit, and the limit per source stops nobody who has many addresses. It is
// more than devicev1.MaxPendingBrowser, so that a crowd meets that limit first.
const browserStartsPerMinute = 120

// commandTimeout bounds how long a machine waits for its change to be stored and to be
// in effect on this node. After it the agent repeats the same request, which is then
// recognized.
const commandTimeout = 20 * time.Second

// NewHandler returns the agent API of dev-docs/device-agent.md 5.9. It expects requests
// with the complete path, below deviceproto.BasePath, and is mounted as
// dnsserver.Spec.Fallback of the devices listener and as api.Options.AgentHandler. On
// SQLite the caller wraps it in the middleware that captures a serving lease.
//
// The handler authenticates every request itself. Without a device credential, a token,
// the check header or a permitted browser enrollment it answers 404 with an empty body
// on every path, and so it does while devices.enabled is false. It calls
// devicecred.MarkConn after a successful check, keeps the limits of 5.9 in memory, and
// sets Cache-Control: no-store on every answer. It writes no secret into a log, an
// error or an audit event.
func NewHandler(opts HandlerOptions) (http.Handler, error) {
	switch {
	case opts.Service == nil:
		return nil, errors.New("devices: HandlerOptions.Service is required")
	case opts.Seen == nil || opts.Report == nil:
		return nil, errors.New("devices: HandlerOptions.Seen and Report are required")
	}
	if opts.ClientAddr == nil {
		opts.ClientAddr = func(r *http.Request) netip.Addr {
			a, _ := netip.ParseAddrPort(r.RemoteAddr)
			return a.Addr()
		}
	}
	return &handler{
		HandlerOptions: opts, s: opts.Service,
		requests:  newLimiter(deviceproto.RequestsPerDeviceMinute, time.Minute),
		reports:   newLimiter(1, deviceproto.StatusSpacingSeconds*time.Second),
		lastWords: newLimiter(1, deviceproto.StatusSpacingSeconds*time.Second),
		failures:  newLimiter(deviceproto.FailedEnrollsPerMinute, time.Minute),
		starts:    newLimiter(deviceproto.BrowserStartsPerMinute, time.Minute),
		anyStart:  newLimiter(browserStartsPerMinute, time.Minute),
		unknown:   newLimiter(unknownTokensPerMinute, time.Minute),
	}, nil
}

type handler struct {
	HandlerOptions
	s *Service

	requests  *limiter // by device
	reports   *limiter // by device
	lastWords *limiter // by device
	failures  *limiter // of enrollments, by source, or by token and source
	starts    *limiter // of browser enrollments, by source
	anyStart  *limiter // of browser enrollments, one key
	unknown   *limiter // of tokens this node does not know, one key
}

// call is one request.
type call struct {
	w    http.ResponseWriter
	r    *http.Request
	cfg  *config.Config
	now  time.Time
	from netip.Addr
	path string // below deviceproto.BasePath
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path, ok := strings.CutPrefix(r.URL.Path, deviceproto.BasePath)
	if !ok {
		path = ""
	}
	c := &call{w: w, r: r, now: h.s.now(), from: h.ClientAddr(r), path: path}
	authorization := r.Header.Values("Authorization")
	credential, presented, isDevice := devicecred.FromAuthorization(authorization)

	cfg, err := h.s.opts.Settings(r.Context())
	if err != nil || cfg == nil {
		if presented { // a scan must not fill the log
			h.s.opts.Logger.ErrorContext(r.Context(), "the agent API has no settings", "error", err)
			c.refuse(deviceproto.ErrKeyUnavailable)
			return
		}
		c.empty(http.StatusNotFound)
		return
	}
	if c.cfg = cfg; !cfg.Devices.Enabled {
		c.empty(http.StatusNotFound)
		return
	}

	if isDevice {
		h.device(c, credential)
		return
	}
	id, sum, _, isToken := devicecred.TokenFromAuthorization(authorization)
	switch {
	case presented && !isToken: // malformed
	case path == deviceproto.PathHello && r.Method == http.MethodGet:
		h.hello(c, presented, id, sum)
		return
	case path == deviceproto.PathEnroll && r.Method == http.MethodPost && (presented || cfg.Devices.Enrollment.Browser):
		h.enroll(c, presented, id, sum)
		return
	}
	c.empty(http.StatusNotFound)
}

// hello is GET /hello without a device credential (5.9.1).
func (h *handler) hello(c *call, token bool, id string, sum [32]byte) {
	ctx := c.r.Context()
	switch check := c.r.Header.Values(deviceproto.HeaderCheck); {
	case token:
		// Uses and expiry are the business of /enroll. A repeated enrollment would
		// otherwise fail before it is recognized.
		t, err := h.token(ctx, id, sum)
		if err != nil {
			c.fail(h, err)
			return
		}
		if t == nil {
			if retry, full := h.failures.full(source(c.from), c.now); full {
				c.limited(retry)
				return
			}
			h.failures.take(source(c.from), c.now)
			c.refuse(deviceproto.ErrKeyTokenInvalid)
			return
		}
		devicecred.MarkConn(ctx)
	case len(check) == 1 && deviceproto.VerifyCheck(h.s.checkKey, check[0], h.s.opts.Now()):
	case len(check) == 0 && c.cfg.Devices.Enrollment.Browser:
	default:
		c.empty(http.StatusNotFound)
		return
	}
	h.greet(c)
}

func (h *handler) greet(c *call) {
	instance, err := h.s.instance(c.r.Context())
	if err != nil {
		c.fail(h, err)
		return
	}
	c.write(http.StatusOK, deviceproto.Hello{
		Instance: instance, Node: h.Node, ProtocolMin: deviceproto.FormatMin, Protocol: deviceproto.FormatMax, Time: deviceproto.NewTime(c.now),
	})
}

// token returns the token as this node knows it, nil when it does not exist or the
// secret is wrong.
func (h *handler) token(ctx context.Context, id string, sum [32]byte) (*devicev1.DeviceToken, error) {
	t := &devicev1.DeviceToken{}
	err := h.s.opts.Reader.Get(ctx, store.Key{Kind: kindToken, Name: id}, t)
	stored := t.Spec.SHA256
	if errors.Is(err, store.ErrNotFound) {
		stored, err = "", nil
	}
	if err != nil {
		return nil, err
	}
	if !same(hexDigest(sum), stored) {
		return nil, nil
	}
	return t, nil
}

// enroll is POST /enroll. This node looks at the token only to keep the limits fair;
// RunAgent decides.
func (h *handler) enroll(c *call, token bool, id string, sum [32]byte) {
	ctx := c.r.Context()
	if h.ReadOnly {
		c.refuse(deviceproto.ErrKeyReadOnly)
		return
	}
	// The failures of others never limit a valid token.
	from := source(c.from)
	failures, known := from, false
	if token {
		t, err := h.token(ctx, id, sum)
		if err != nil {
			c.fail(h, err)
			return
		}
		if known = t != nil; known {
			failures = t.Name + " " + from
			devicecred.MarkConn(ctx)
		}
	}
	if retry, full := h.failures.full(failures, c.now); full {
		c.limited(retry)
		return
	}
	cmd := EnrollCommand{Source: c.from}
	if !c.format(&cmd.Format) || !c.body(deviceproto.MaxRequestBytes, &cmd.Request) {
		h.failures.take(failures, c.now)
		return
	}
	code := ""
	switch {
	case token && cmd.Request.Activation == deviceproto.ActivationToken:
		cmd.Token = &Proof{ID: id, SHA256: hexDigest(sum)}
		if known {
			break
		}
		if retry, ok := h.unknown.take("", c.now); !ok {
			c.limited(retry)
			return
		}
	case !token && cmd.Request.Activation == deviceproto.ActivationBrowser:
		if retry, ok := h.starts.take(from, c.now); !ok {
			c.limited(retry)
			return
		}
		if retry, ok := h.anyStart.take("", c.now); !ok {
			c.limited(retry)
			return
		}
		code = deviceproto.NewActivationCode()
		cmd.CodeSHA256 = deviceproto.ActivationDigest(code)
	default:
		h.failures.take(failures, c.now)
		c.refuse(deviceproto.ErrKeyInvalid)
		return
	}

	out, err := h.run(ctx, AgentCommand{Enroll: &cmd})
	if err != nil {
		c.fail(h, err)
		return
	}
	if out.Error != nil {
		if out.Status < http.StatusInternalServerError && out.Status != http.StatusTooManyRequests {
			h.failures.take(failures, c.now)
		}
		c.result(out)
		return
	}
	if out.Device == nil {
		c.fail(h, errors.New("devices: an enrollment without a device"))
		return
	}
	devicecred.MarkConn(ctx)
	if out.CodeExpiresAt == nil {
		h.Seen(out.Device.ID, c.from)
	}
	reply := deviceproto.EnrollReply{Device: *out.Device, Config: out.Config}
	if out.CodeExpiresAt != nil {
		reply.Activation = &deviceproto.ActivationCode{
			URL: c.cfg.DeviceActivationURL(), Code: deviceproto.FormatActivationCode(code), ExpiresAt: *out.CodeExpiresAt,
		}
	}
	c.write(out.Status, reply)
}

// device is every request with a well-formed device credential.
func (h *handler) device(c *call, p devicecred.Presented) {
	ctx := c.r.Context()
	d, err := h.s.opts.Reader.DeviceByCredential(ctx, p.ID)
	if errors.Is(err, store.ErrNotFound) {
		d, err = nil, nil
	}
	if err != nil {
		c.fail(h, err)
		return
	}
	var used *devicev1.DeviceCredential
	stored := ""
	if d != nil {
		if used = credentialOf(d, p.ID); used != nil {
			stored = used.SHA256
		}
	}
	proof := Proof{ID: p.ID, SHA256: hexDigest(p.Sum)}
	if !same(proof.SHA256, stored) || used.Form != devicev1.FormHeader || d.Lapsed(c.now) {
		c.refuse(deviceproto.ErrKeyDeviceUnknown)
		return
	}
	devicecred.MarkConn(ctx)

	type route struct {
		method string
		serve  func(*call, *devicev1.Device, *devicev1.DeviceCredential, Proof)
	}
	at, ok := map[string]route{
		deviceproto.PathHello:  {http.MethodGet, func(c *call, _ *devicev1.Device, _ *devicev1.DeviceCredential, _ Proof) { h.greet(c) }},
		deviceproto.PathConfig: {http.MethodGet, h.config},
		deviceproto.PathStatus: {http.MethodPost, h.status},
		deviceproto.PathRotate: {http.MethodPost, h.rotate},
		deviceproto.PathDevice: {http.MethodDelete, h.leave},
	}[c.path]
	switch {
	case !ok:
		c.empty(http.StatusNotFound)
		return
	case c.r.Method != at.method:
		c.w.Header().Set("Allow", at.method)
		c.empty(http.StatusMethodNotAllowed)
		return
	}
	if retry, ok := h.requests.take(d.Name, c.now); !ok {
		c.limited(retry)
		return
	}
	// Anybody can start a browser enrollment. Until somebody has confirmed its code it
	// gets no entry in the status, which stays for a day.
	if key := barred(d, used, c.now); d.Spec.Activation == nil && (key == "" || key == deviceproto.ErrKeyDevicePending) {
		h.Seen(d.Name, c.from)
	}
	at.serve(c, d, used, proof)
}

// config is GET /config (5.9.3).
func (h *handler) config(c *call, d *devicev1.Device, used *devicev1.DeviceCredential, _ Proof) {
	format := 0
	if key := barred(d, used, c.now); key != "" {
		if key == deviceproto.ErrKeyDevicePending && d.Spec.Activation != nil {
			key = deviceproto.ErrKeyDeviceUnconfirmed // the agent goes on showing the code
		}
		c.refuse(key)
		return
	}
	if !c.format(&format) {
		return
	}
	rotate := !h.ReadOnly && editable(d) && due(c.cfg, used, c.now, 0)
	cfg, err := h.s.config(c.r.Context(), h.s.opts.Reader, c.cfg, d, format, rotate)
	if err != nil {
		c.fail(h, err)
		return
	}
	tag := `"` + cfg.Tag + `"`
	c.w.Header().Set("ETag", tag)
	if !rotate && matches(c.r.Header.Values("If-None-Match"), tag) {
		c.empty(http.StatusNotModified)
		return
	}
	c.write(http.StatusOK, cfg)
}

// matches reads If-None-Match, a list of tags in which W/ makes no difference.
func matches(values []string, tag string) bool {
	for _, v := range values {
		for t := range strings.SplitSeq(v, ",") {
			if t = strings.TrimSpace(t); t == "*" || strings.TrimPrefix(t, "W/") == tag {
				return true
			}
		}
	}
	return false
}

// status is POST /status (5.9.4).
func (h *handler) status(c *call, d *devicev1.Device, used *devicev1.DeviceCredential, _ Proof) {
	format := 0
	if key := barred(d, used, c.now); key != "" {
		c.refuse(key)
		return
	}
	var report deviceproto.Status
	if !c.format(&format) || !c.body(deviceproto.MaxStatusBytes, &report) {
		return
	}
	reports := h.reports
	if report.Reason == deviceproto.ReasonNotRunning {
		// The last word of an agent that is being removed (11.9). It cannot wait, and nobody
		// repeats it.
		reports = h.lastWords
	}
	if retry, ok := reports.take(d.Name, c.now); !ok {
		c.limited(retry)
		return
	}
	h.Report(d.Name, report)
	c.empty(http.StatusNoContent)
}

// rotate is POST /rotate (5.9.5).
func (h *handler) rotate(c *call, d *devicev1.Device, used *devicev1.DeviceCredential, proof Proof) {
	if h.ReadOnly {
		c.refuse(deviceproto.ErrKeyReadOnly)
		return
	}
	if key := barred(d, used, c.now); key != "" {
		c.refuse(key)
		return
	}
	cmd := RotateCommand{Credential: proof}
	var request deviceproto.RotateRequest
	if !c.format(&cmd.Format) || !c.body(deviceproto.MaxRequestBytes, &request) {
		return
	}
	cmd.New = request.Credential
	out, err := h.run(c.r.Context(), AgentCommand{Rotate: &cmd})
	switch {
	case err != nil:
		c.fail(h, err)
	case out.Error != nil:
		c.result(out)
	case out.Config == nil:
		c.fail(h, errors.New("devices: a rotation without a config"))
	default:
		c.write(out.Status, out.Config)
	}
}

// leave is DELETE /device (5.9.6).
func (h *handler) leave(c *call, d *devicev1.Device, _ *devicev1.DeviceCredential, proof Proof) {
	if h.ReadOnly {
		c.refuse(deviceproto.ErrKeyReadOnly)
		return
	}
	out, err := h.run(c.r.Context(), AgentCommand{Leave: &LeaveCommand{Credential: proof}})
	switch {
	case err != nil:
		c.fail(h, err)
	case out.Error != nil:
		c.result(out)
	default:
		h.s.opts.Forget(d.Name)
		c.empty(http.StatusNoContent)
	}
}

// run carries out a command on the primary: here, or through Forward.
func (h *handler) run(ctx context.Context, command AgentCommand) (AgentResult, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if h.Forward != nil {
		if out, handled, err := h.Forward(ctx, command); handled || err != nil {
			return out, err
		}
	}
	var out AgentResult
	err := h.s.opts.Runner.Run(ctx, Command{}, func(ctx context.Context, tx Tx) error {
		result, err := h.s.RunAgent(ctx, tx, command)
		if err != nil {
			return err
		}
		out = result
		if !result.Changed {
			return ErrUnchanged
		}
		return nil
	})
	if errors.Is(err, ErrUnchanged) {
		err = nil
	}
	return out, err
}

// format reads the header Kudurru-Agent-Format into n, or answers 400.
func (c *call) format(n *int) bool {
	values := c.r.Header.Values(deviceproto.HeaderFormat)
	if len(values) == 1 {
		v, err := strconv.Atoi(values[0])
		if err == nil && strconv.Itoa(v) == values[0] && v >= deviceproto.FormatMin && v <= deviceproto.FormatMax {
			*n = v
			return true
		}
	}
	c.refuse(deviceproto.ErrKeyFormatUnsupported)
	return false
}

// body reads one JSON body into v, or answers 400 or 413. The content type keeps web
// pages out: a browser sends a form or text to another site without asking first, and
// never JSON.
func (c *call) body(limit int64, v any) bool {
	kind, _, err := mime.ParseMediaType(c.r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || len(c.r.Header.Values("Content-Type")) != 1 {
		c.refuse(deviceproto.ErrKeyInvalid)
		return false
	}
	if c.r.ContentLength > limit {
		c.refuse(deviceproto.ErrKeyTooLarge)
		return false
	}
	data, err := io.ReadAll(io.LimitReader(c.r.Body, limit+1))
	switch {
	case err != nil:
		c.refuse(deviceproto.ErrKeyInvalid)
		return false
	case int64(len(data)) > limit:
		c.refuse(deviceproto.ErrKeyTooLarge)
		return false
	case deviceproto.DecodeStrict(data, v) != nil:
		c.refuse(deviceproto.ErrKeyInvalid)
		return false
	}
	return true
}

// write sends a JSON body.
func (c *call) write(status int, v any) {
	data, err := deviceproto.Encode(v)
	if err != nil {
		status, data = http.StatusInternalServerError, nil
	}
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(status)
	_, _ = c.w.Write(data)
}

func (c *call) empty(status int) { c.w.WriteHeader(status) }

func (c *call) refuse(key deviceproto.ErrorKey) { c.result(refusal(key)) }

func (c *call) limited(retry time.Duration) {
	out := refusal(deviceproto.ErrKeyRateLimited)
	out.RetryAfter = max(int((retry+time.Second-1)/time.Second), 1)
	c.result(out)
}

// result sends the refusal of a command.
func (c *call) result(out AgentResult) {
	if out.RetryAfter > 0 {
		c.w.Header().Set("Retry-After", strconv.Itoa(out.RetryAfter))
	}
	c.write(out.Status, deviceproto.ErrorBody{Error: *out.Error})
}

// passing are the errors of Runner and Forward that an agent may see by their key; it
// repeats the same body then.
var passing = []deviceproto.ErrorKey{
	deviceproto.ErrKeyUnavailable, deviceproto.ErrKeyGenerationPending, deviceproto.ErrKeyCompletionUnknown, deviceproto.ErrKeyReadOnly,
}

// fail answers a fault. Its cause goes to the log and never to the machine.
func (c *call) fail(h *handler, err error) {
	ctx := c.r.Context()
	key := deviceproto.ErrKeyInternal
	retry := 0
	var known *api.Error
	switch {
	case errors.As(err, &known):
		key = deviceproto.ErrKeyUnavailable
		if known.Status >= http.StatusInternalServerError && slices.Contains(passing, deviceproto.ErrorKey(known.Body.Key)) {
			key = deviceproto.ErrorKey(known.Body.Key)
		}
		retry, _ = strconv.Atoi(known.GetHeaders().Get("Retry-After"))
	case errors.Is(err, errNoConfig), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrClosed):
		key = deviceproto.ErrKeyUnavailable
	}
	h.s.opts.Logger.WarnContext(ctx, "the agent API cannot answer", "path", c.path, "key", string(key), "error", err)
	out := refusal(key)
	if retry > 0 {
		out.RetryAfter = retry
	}
	c.result(out)
}
