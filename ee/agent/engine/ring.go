package engine

import (
	"bytes"
	"sync"
)

// ringBytes is how much of the log a diagnosis bundle holds.
const ringBytes = 512 << 10

// Ring keeps the end of the log in memory for the diagnosis bundle, because the log
// itself belongs to the system on Linux. It is an io.Writer for a slog handler; the zero
// value is ready.
type Ring struct {
	mu  sync.Mutex
	buf []byte
}

// Write implements io.Writer.
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if over := len(r.buf) - ringBytes; over > 0 {
		// Whole lines only, and more than needed, so that not every write moves the rest.
		rest := r.buf[min(over+ringBytes/8, len(r.buf)):]
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			rest = rest[i+1:]
		}
		r.buf = append([]byte(nil), rest...)
	}
	return len(p), nil
}

// Bytes returns a copy.
func (r *Ring) Bytes() []byte {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Clone(r.buf)
}
