package deviceproto

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

// ErrInvalid is wrapped by every error of DecodeStrict and of the Validate
// methods. The server answers 400 invalid; the agent drops the reply.
var ErrInvalid = errors.New("invalid body")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// DecodeStrict reads one JSON body of the agent API into v, a pointer to one of
// the types of this package, and then calls its Validate method.
//
// It refuses an unknown or repeated field, a field name in another case, a wrong
// type, data after the end and invalid UTF-8. It also refuses a body in which a
// field is missing, or null where the specification does not allow it: every
// field of a format is always present (dev-docs/device-agent.md 5.1), and a
// missing "strict" must not be read as false. After an error v must not be used.
func DecodeStrict(data []byte, v any) error {
	if err := json.Unmarshal(data, v, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	// What was read, written again, must be the same body. This finds what the
	// decoder passes over silently: a missing field and a null.
	again, err := Encode(v)
	if err != nil {
		return err
	}
	got, want := jsontext.Value(bytes.Clone(data)), jsontext.Value(again)
	if err := errors.Join(got.Canonicalize(), want.Canonicalize()); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if !bytes.Equal(got, want) {
		return invalid("a field is missing or null, or a value is not in its fixed form")
	}
	if c, ok := v.(interface{ Validate() error }); ok {
		return c.Validate()
	}
	return nil
}

// Encode writes a body of the agent API: compact JSON in UTF-8, the fields in the
// order of their type, an empty list as [], no escaping for HTML. Equal values
// give equal bytes.
func Encode(v any) ([]byte, error) {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("deviceproto: encode: %w", err)
	}
	return b, nil
}

// DecodeHello reads the reply of GET /hello. Unknown fields are ignored, because
// this is where the two sides find a common format.
func DecodeHello(data []byte) (Hello, error) {
	var h Hello
	if err := json.Unmarshal(data, &h); err != nil {
		return Hello{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return h, h.Validate()
}

// DecodeError reads the body of an answer with a status of 400 and above. Unknown
// fields and unknown keys are ignored. A body that is not the error body, such as
// the page of a proxy, gives an ErrorInfo without a key; the agent then goes by
// the HTTP status alone.
func DecodeError(data []byte) ErrorInfo {
	var b ErrorBody
	if json.Unmarshal(data, &b) != nil {
		return ErrorInfo{}
	}
	return b.Error
}

// Time is a time on the wire: RFC 3339 in UTC with whole seconds and Z
// (2026-12-25T08:00:00Z).
type Time struct{ t time.Time }

const timeLayout = "2006-01-02T15:04:05Z"

// NewTime cuts t to whole seconds in UTC.
func NewTime(t time.Time) Time { return Time{t.UTC().Truncate(time.Second)} }

// Time returns the time in UTC.
func (t Time) Time() time.Time { return t.t.UTC() }

// IsZero reports whether t was never set.
func (t Time) IsZero() bool { return t.t.IsZero() }

// String returns the wire form.
func (t Time) String() string { return t.Time().Format(timeLayout) }

// MarshalText writes the wire form.
func (t Time) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// UnmarshalText accepts only the wire form: no other zone, no fraction.
func (t *Time) UnmarshalText(b []byte) error {
	v, err := time.Parse(timeLayout, string(b))
	if err != nil || v.Format(timeLayout) != string(b) {
		return errors.New("a time must have the form 2006-01-02T15:04:05Z")
	}
	t.t = v
	return nil
}
