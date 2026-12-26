package agenttest

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

func quiet() *log.Logger { return log.New(io.Discard, "", 0) }

// Fail writes an error of the agent API, for SetIntercept too.
func Fail(w http.ResponseWriter, key deviceproto.ErrorKey, message string) {
	FailStatus(w, key.Status(), key, message)
}

// FailStatus is Fail with a status of the caller's.
func FailStatus(w http.ResponseWriter, status int, key deviceproto.ErrorKey, message string) {
	body, err := deviceproto.Encode(deviceproto.ErrorBody{Error: deviceproto.ErrorInfo{Key: key, Message: message}})
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func reply(w http.ResponseWriter, status int, v any) {
	body, err := deviceproto.Encode(v)
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Mutate returns an interceptor that changes the body of the successful replies to one
// request, such as "GET /config".
func Mutate(request string, f func([]byte) []byte) func(http.ResponseWriter, *http.Request, http.Handler) {
	return func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method+" "+strings.TrimPrefix(r.URL.Path, deviceproto.BasePath) != request {
			next.ServeHTTP(w, r)
			return
		}
		b := &buffer{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(b, r)
		for k, v := range b.header {
			w.Header()[k] = v
		}
		if b.status < 300 && len(b.body) > 0 {
			b.body = f(b.body)
		}
		w.WriteHeader(b.status)
		_, _ = w.Write(b.body)
	}
}

// Lose returns an interceptor that carries out the first n requests of one kind and
// breaks the connection instead of answering.
func Lose(request string, n int) func(http.ResponseWriter, *http.Request, http.Handler) {
	left := make(chan struct{}, n)
	for range n {
		left <- struct{}{}
	}
	return func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method+" "+strings.TrimPrefix(r.URL.Path, deviceproto.BasePath) == request {
			select {
			case <-left:
				next.ServeHTTP(&buffer{header: http.Header{}}, r)
				panic(http.ErrAbortHandler)
			default:
			}
		}
		next.ServeHTTP(w, r)
	}
}

type buffer struct {
	header http.Header
	status int
	body   []byte
}

func (b *buffer) Header() http.Header { return b.header }
func (b *buffer) WriteHeader(s int)   { b.status = s }
func (b *buffer) Write(p []byte) (int, error) {
	b.body = append(b.body, p...)
	return len(p), nil
}

// api is the agent API of 5.9.
func (s *Server) api(w http.ResponseWriter, r *http.Request, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path == deviceproto.PathHello && r.Method == http.MethodGet {
		s.hello(w, r)
		return
	}
	if path == deviceproto.PathEnroll && r.Method == http.MethodPost {
		s.enroll(w, r)
		return
	}
	d, refusal, present, ok := s.verify(r)
	if !present || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch refusal {
	case deviceproto.RefusalUnknown:
		Fail(w, deviceproto.ErrKeyDeviceUnknown, "this server does not know the device")
		return
	case deviceproto.RefusalDisabled:
		Fail(w, deviceproto.ErrKeyDeviceDisabled, "the device is disabled")
		return
	case deviceproto.RefusalExpired:
		Fail(w, deviceproto.ErrKeyDeviceExpired, "the credential has expired")
		return
	case deviceproto.RefusalPending:
		switch {
		case path == deviceproto.PathConfig && d.Code != "":
			Fail(w, deviceproto.ErrKeyDeviceUnconfirmed, "nobody has confirmed the code")
			return
		case path != deviceproto.PathDevice:
			Fail(w, deviceproto.ErrKeyDevicePending, "the device waits for approval")
			return
		}
	}
	switch r.Method + " " + path {
	case "GET " + deviceproto.PathConfig:
		if !s.format(w, r) {
			return
		}
		c := s.config(d)
		if r.Header.Get("If-None-Match") == strconv.Quote(c.Tag) && !c.Rotate {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", strconv.Quote(c.Tag))
		reply(w, http.StatusOK, c)
	case "POST " + deviceproto.PathStatus:
		var st deviceproto.Status
		if !s.format(w, r) || !read(w, r, deviceproto.MaxStatusBytes, &st) {
			return
		}
		d.Statuses = append(d.Statuses, st)
		w.WriteHeader(http.StatusNoContent)
	case "POST " + deviceproto.PathRotate:
		s.rotate(w, r, d)
	case "DELETE " + deviceproto.PathDevice:
		if s.policy.Protected {
			Fail(w, deviceproto.ErrKeyDeviceProtected, "the group is protected")
			return
		}
		delete(s.devices, d.ID)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) format(w http.ResponseWriter, r *http.Request) bool {
	n, err := strconv.Atoi(r.Header.Get(deviceproto.HeaderFormat))
	if err != nil || n < s.min || n > s.max {
		Fail(w, deviceproto.ErrKeyFormatUnsupported, "the format is not supported")
		return false
	}
	return true
}

func read(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		Fail(w, deviceproto.ErrKeyTooLarge, "the body is too large")
		return false
	}
	if err := deviceproto.DecodeStrict(body, v); err != nil || r.Header.Get("Content-Type") != "application/json" {
		Fail(w, deviceproto.ErrKeyInvalid, fmt.Sprint("the body is not valid: ", err))
		return false
	}
	return true
}

// tokenOf returns the token of a request. usable is false after an answer was written.
func (s *Server) tokenOf(w http.ResponseWriter, r *http.Request) (t *token, id string, usable bool) {
	id, sum, present, ok := devicecred.TokenFromAuthorization(r.Header.Values("Authorization"))
	switch {
	case !present:
		if !s.browser {
			w.WriteHeader(http.StatusNotFound)
		}
		return nil, "", s.browser
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		return nil, "", false
	case s.tokens[id] == nil || s.tokens[id].sum != sum:
		Fail(w, deviceproto.ErrKeyTokenInvalid, "the enrollment token is not valid")
		return nil, "", false
	}
	return s.tokens[id], id, true
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	if d, _, _, _ := s.verify(r); d == nil {
		if _, _, usable := s.tokenOf(w, r); !usable {
			return
		}
	}
	reply(w, http.StatusOK, deviceproto.Hello{Instance: s.instance, Node: s.node, ProtocolMin: s.min, Protocol: s.max, Time: deviceproto.NewTime(time.Now())})
}

func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	var in deviceproto.EnrollRequest
	if !s.format(w, r) || !read(w, r, deviceproto.MaxRequestBytes, &in) {
		return
	}
	t, tokenID, usable := s.tokenOf(w, r)
	if !usable {
		return
	}
	if (t == nil) != (in.Activation == deviceproto.ActivationBrowser) {
		Fail(w, deviceproto.ErrKeyInvalid, "the activation does not fit")
		return
	}
	sum, _ := devicecred.ParseDigest(in.Credential.SHA256)
	for _, d := range s.devices {
		for _, c := range d.credentials {
			if c.id != in.Credential.ID {
				continue
			}
			if c.sum != sum || d.token != tokenID && (t == nil || t.Device != d.ID) {
				Fail(w, deviceproto.ErrKeyCredentialConflict, "the credential exists")
				return
			}
			if t == nil {
				d.Code = deviceproto.FormatActivationCode(deviceproto.NewActivationCode())
			}
			s.enrolled(w, http.StatusOK, d)
			return
		}
	}
	switch {
	case s.readOnly:
		Fail(w, deviceproto.ErrKeyReadOnly, "this node cannot store a device")
		return
	case t != nil && t.Expired:
		Fail(w, deviceproto.ErrKeyTokenExpired, "the link has expired")
		return
	case t != nil && t.uses >= t.MaxUses:
		Fail(w, deviceproto.ErrKeyTokenUsed, "the link was already used")
		return
	}
	if t != nil {
		t.uses++
	}
	cred := credential{id: in.Credential.ID, sum: sum}
	if t != nil && t.Device != "" {
		d := s.devices[t.Device]
		if d == nil {
			Fail(w, deviceproto.ErrKeyTokenInvalid, "the device of this link is gone")
			return
		}
		d.credentials, d.Facts, d.token = []credential{cred}, in.Device, tokenID
		s.enrolled(w, http.StatusCreated, d)
		return
	}
	d := &Device{ID: cred.id, Name: s.slug(in.Device.Hostname), DisplayName: in.Device.Hostname, State: "active", Facts: in.Device, credentials: []credential{cred}, token: tokenID}
	if t == nil {
		d.State, d.Code = "pending", deviceproto.FormatActivationCode(deviceproto.NewActivationCode())
	} else if t.Approval {
		d.State = "pending"
	}
	s.devices[d.ID] = d
	s.enrolled(w, http.StatusCreated, d)
}

func (s *Server) enrolled(w http.ResponseWriter, status int, d *Device) {
	out := deviceproto.EnrollReply{Device: deviceproto.EnrolledDevice{ID: d.ID, Name: d.Name, DisplayName: d.DisplayName, State: deviceproto.StateActive}}
	if d.State == "pending" {
		out.Device.State = deviceproto.StatePending
		if d.Code != "" {
			out.Activation = &deviceproto.ActivationCode{
				URL: "https://dns.home.example/devices/activate", Code: d.Code,
				ExpiresAt: deviceproto.NewTime(time.Now().Add(deviceproto.ActivationSeconds * time.Second)),
			}
		}
	} else {
		out.Config = s.config(d)
	}
	reply(w, status, out)
}

func (s *Server) slug(hostname string) string {
	name := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(hostname)), "-")
	if name = strings.TrimRight(name[:min(len(name), 36)], "-"); name == "" {
		name = "device"
	}
	taken := func(n string) bool {
		for _, d := range s.devices {
			if d.Name == n {
				return true
			}
		}
		return false
	}
	out := name
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s-%d", name, i)
	}
	return out
}

func (s *Server) rotate(w http.ResponseWriter, r *http.Request, d *Device) {
	var in deviceproto.RotateRequest
	if !s.format(w, r) || !read(w, r, deviceproto.MaxRequestBytes, &in) {
		return
	}
	sum, _ := devicecred.ParseDigest(in.Credential.SHA256)
	repeated := slices.ContainsFunc(d.credentials, func(c credential) bool { return c.id == in.Credential.ID && c.sum == sum })
	switch {
	case repeated:
	case !d.Rotate:
		Fail(w, deviceproto.ErrKeyRotationNotDue, "the rotation is not due")
		return
	default:
		p, _, _ := devicecred.FromAuthorization(r.Header.Values("Authorization"))
		for i := range d.credentials {
			if d.credentials[i].id == p.ID {
				d.credentials[i].expires = time.Now().Add(deviceproto.RotationOverlapSeconds * time.Second)
			}
		}
		d.credentials = append(d.credentials, credential{id: in.Credential.ID, sum: sum})
		d.Rotate = false
	}
	c := s.config(d)
	c.Rotate = false
	reply(w, http.StatusOK, c)
}
