package ipc

import (
	"bufio"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Caller is who asks. Both facts come from the operating system: Admin from the
// endpoint that let the caller in, User from the connection.
type Caller struct {
	User  string
	Admin bool
}

// Handler carries out one request. It sends one Response with reply, or several for the
// operations that say so. An error becomes a Response without OK; use Refuse for one
// that the caller may see as it is.
type Handler func(ctx context.Context, c Caller, r Request, reply func(Response) error) error

// Refusal is an error with a sentence for people and a word for programs.
type Refusal struct{ Code, Message string }

// Error implements error.
func (r *Refusal) Error() string { return r.Message }

// Refuse returns a Refusal.
func Refuse(code, format string, args ...any) error {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Server answers on the two endpoints. The limits per user hold for both together.
type Server struct {
	handler Handler

	mu      sync.Mutex
	open    map[string]int // every connection of a user, those that wait for a place too
	conns   map[string]int // those with a place
	changes map[string][]time.Time
}

// waitingPerUser is the number of connections of a user beyond his limit that wait for a
// place. More are closed without a word, or they would take the places of the others.
const waitingPerUser = 2

// An endpoint is broken after this many failures in a row, that is after 5 seconds.
const (
	failuresAtMost = 100
	failureRest    = 50 * time.Millisecond
)

// NewServer returns a server for handler.
func NewServer(handler Handler) *Server {
	return &Server{handler: handler, open: map[string]int{}, conns: map[string]int{}, changes: map[string][]time.Time{}}
}

// Serve answers on one endpoint until ctx ends, and closes the listener. user asks the
// operating system who opened a connection.
func (s *Server) Serve(ctx context.Context, l net.Listener, admin bool, user func(net.Conn) (string, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	var conns sync.WaitGroup
	defer conns.Wait()
	slots := make(chan struct{}, MaxConns)
	for failed := 0; ; {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if failed++; errors.Is(err, net.ErrClosed) || failed > failuresAtMost {
				return err
			}
			// Too many open files, for example. It may pass.
			select {
			case <-time.After(failureRest):
			case <-ctx.Done():
			}
			continue
		}
		failed = 0
		select {
		case slots <- struct{}{}:
			conns.Go(func() {
				defer func() { <-slots }()
				s.serve(ctx, c, admin, user)
			})
		default:
			_ = c.Close()
		}
	}
}

func (s *Server) serve(ctx context.Context, c net.Conn, admin bool, user func(net.Conn) (string, error)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer func() {
		stop()
		_ = c.Close()
	}()
	name, err := user(c)
	if err != nil {
		return // nobody whom the system knows
	}
	if !s.count(s.open, name, MaxConnsPerUser+waitingPerUser) {
		return
	}
	defer s.discount(s.open, name)
	reply := func(r Response) error { return writeLine(c, r) }
	if !s.enter(ctx, name) {
		_ = reply(refused(Refuse(CodeBusy, "too many connections of this user; close one and try again")))
		return
	}
	defer s.discount(s.conns, name)
	_ = c.SetReadDeadline(time.Now().Add(Timeout))
	in := bufio.NewReaderSize(c, 4096)
	line, err := readLine(in)
	if err != nil {
		return
	}
	r, err := ParseRequest(line)
	switch {
	case err != nil:
	case r.Op.Admin() && !admin:
		err = Refuse(CodeAdminRequired, "this needs administrator rights")
	case !admin && r.Op.changes() && !s.change(name):
		err = Refuse(CodeBusy, "too many requests; try again in a minute")
	default:
		// The caller hangs up when it has seen enough of a stream.
		_ = c.SetReadDeadline(time.Time{})
		go func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(in, MaxLine))
			cancel()
		}()
		err = s.handler(ctx, Caller{User: name, Admin: admin}, r, reply)
	}
	if err != nil {
		_ = reply(refused(err))
	}
}

func refused(err error) Response {
	if r := (*Refusal)(nil); errors.As(err, &r) {
		return Response{Error: r.Message, Code: r.Code}
	}
	return Response{Error: "the agent could not do this; its log says why", Code: CodeInternal}
}

// enter takes a place for a connection. When the user has none left it waits a moment,
// because a command that has its answer may still be hanging up.
func (s *Server) enter(ctx context.Context, user string) bool {
	for range 20 {
		if s.count(s.conns, user, MaxConnsPerUser) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
	return false
}

// count adds a connection of a user unless he has that many already.
func (s *Server) count(of map[string]int, user string, most int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if of[user] >= most {
		return false
	}
	of[user]++
	return true
}

func (s *Server) discount(of map[string]int, user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if of[user]--; of[user] <= 0 {
		delete(of, user)
	}
}

func (s *Server) change(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for name, list := range s.changes { // users who are gone leave nothing behind
		for len(list) > 0 && now.Sub(list[0]) >= time.Minute {
			list = list[1:]
		}
		if s.changes[name] = list; len(list) == 0 {
			delete(s.changes, name)
		}
	}
	if len(s.changes[user]) >= ChangesPerMinute {
		return false
	}
	s.changes[user] = append(s.changes[user], now)
	return true
}

// ParseRequest reads the line of a caller. Unknown fields are refused.
func ParseRequest(line []byte) (Request, error) {
	var r Request
	if err := json.Unmarshal(line, &r, json.RejectUnknownMembers(true)); err != nil {
		// The decoder's error could quote a link or a code.
		return Request{}, Refuse(CodeInvalid, "the request is not valid; the command and the service may have different versions")
	}
	return r, nil
}

var errLong = errors.New("the line is too long")

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > MaxLine {
			return nil, errLong
		}
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func writeLine(c net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) >= MaxLine {
		return errLong
	}
	_ = c.SetWriteDeadline(time.Now().Add(Timeout))
	_, err = c.Write(append(b, '\n'))
	return err
}
