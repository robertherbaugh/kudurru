package store

import (
	json "encoding/json/v2"
	"errors"
	"log/slog"
	"slices"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Managed is the policy that a device management system writes (dev-docs/device-agent.md
// 11.8). It is only read. The stricter of it and the server's settings wins; no key
// loosens those settings or names another server after the enrollment.
type Managed struct {
	// EnrollmentLink enrolls a machine that is not enrolled, once per link.
	EnrollmentLink string `json:"EnrollmentLink"`
	// AllowPause false forbids a pause; absent means true.
	AllowPause *bool `json:"AllowPause"`
	// MaxPauseMinutes is an upper bound; absent means none.
	MaxPauseMinutes *int `json:"MaxPauseMinutes"`
	// HideTray hides the icon; the service works the same.
	HideTray bool   `json:"HideTray"`
	LogLevel string `json:"LogLevel"` // info or debug
}

// Problem is why a policy is not used, or used with a warning.
type Problem string

// The problems.
const (
	NoProblem Problem = ""
	// Untrusted: the file is a link, does not belong to root, or others can write it.
	Untrusted Problem = "untrusted"
	// Invalid: it is no valid policy. Nothing of it is used.
	Invalid Problem = "invalid"
	// Readable: it is used, but others can read it, and it may hold a token.
	Readable Problem = "readable"
)

// maxManaged is more than a link and five keys need.
const maxManaged = 64 << 10

var errManaged = errors.New("the managed policy is not valid")

// ParseManaged reads the policy as JSON. Unknown keys and wrong types are refused as a
// whole: a misspelled AllowPause must not silently allow it.
func ParseManaged(b []byte) (Managed, error) {
	var m Managed
	if len(b) > maxManaged || json.Unmarshal(b, &m, json.RejectUnknownMembers(true)) != nil {
		return Managed{}, errManaged // the decoder's error could quote the link
	}
	if m.LogLevel != "" && !slices.Contains([]string{"info", "debug"}, m.LogLevel) || m.MaxPauseMinutes != nil && *m.MaxPauseMinutes < 0 {
		return Managed{}, errManaged
	}
	return m, nil
}

// PauseLimit is the stricter of the server's limit in seconds and this policy.
func (m Managed) PauseLimit(server int) int {
	if m.AllowPause != nil && !*m.AllowPause {
		return 0
	}
	if m.MaxPauseMinutes != nil {
		return min(server, min(server, *m.MaxPauseMinutes)*60) // the inner one keeps a large number from overflowing
	}
	return server
}

// LinkDigest is what State.ManagedUsed keeps of a link.
func (m Managed) LinkDigest() string {
	if m.EnrollmentLink == "" {
		return ""
	}
	b, err := deviceproto.ParseBundle(m.EnrollmentLink)
	if err != nil {
		return devicecred.Hash(m.EnrollmentLink)
	}
	// The same bundle with other white space, or with the prefix of a link, is the same.
	encoded, err := b.Encode()
	if err != nil {
		return devicecred.Hash(m.EnrollmentLink)
	}
	return devicecred.Hash(encoded)
}

// Level is the log level.
func (m Managed) Level() slog.Level {
	if m.LogLevel == "debug" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
