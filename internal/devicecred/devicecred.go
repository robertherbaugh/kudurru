// Package devicecred is the format of device credentials and enrollment tokens
// (dev-docs/device-agent.md 5.2): how they are made, recognized and hashed.
// Server and agent share it, so it imports only the standard library.
//
//	agent credential    kdd_<id>_<43 of base64url>   60 characters, 256 random bits
//	profile credential  kdd-<id>-<32 of base32>      49 characters, 160 random bits
//	enrollment token    kde_<id>_<43 of base64url>   60 characters, 256 random bits
//
// The parts are read by position, because base64url contains '_' and '-'. An
// ID is 12 characters of a-z2-7. What a server stores is the SHA-256 of the
// complete string; a slow password hash would be wrong, because the secrets are
// random and the check runs once per query.
//
// The functions that read a value from the network drop the raw string: only the
// ID, the digest and the form travel on, so no later error, log line or trace
// attribute can hold a secret.
package devicecred

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// Form is how a credential is presented. A stored credential has exactly one
// form, and a server refuses it in the other one.
type Form uint8

// The forms. The zero value is no form.
const (
	// FormHeader is the agent's credential: a bearer token in the Authorization
	// header, or the value of the private PROXY protocol TLV 0xE2.
	FormHeader Form = 1
	// FormPath is the credential of a native profile: the last path segment of
	// the DNS over HTTPS URL.
	FormPath Form = 2
)

// String returns the spelling that the stored objects and the API use: header
// or path, and the empty string for an unknown form.
func (f Form) String() string {
	switch f {
	case FormHeader:
		return "header"
	case FormPath:
		return "path"
	}
	return ""
}

// ParseForm reads the spelling of String. ok is false for any other string.
func ParseForm(s string) (f Form, ok bool) {
	switch s {
	case "header":
		return FormHeader, true
	case "path":
		return FormPath, true
	}
	return 0, false
}

// Lengths of the complete strings and of an ID.
const (
	IDLen     = 12
	HeaderLen = 60 // agent credential
	PathLen   = 49 // profile credential
	TokenLen  = 60 // enrollment token
)

const (
	headerPrefix = "kdd_"
	pathPrefix   = "kdd-"
	tokenPrefix  = "kde_"
	prefixLen    = 4
	secretAt     = prefixLen + IDLen + 1
	secretBytes  = 32
	pathBytes    = 20
	bearer       = "bearer"
)

var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// Presented is a well-formed credential as somebody showed it. It proves
// nothing: the policy index compares Sum with the stored digest of ID in
// constant time and requires the stored form.
type Presented struct {
	ID   string
	Sum  [sha256.Size]byte
	Form Form
}

// FromAuthorization reads an agent credential from the values of the
// Authorization headers of a DNS request, or of an agent API request that must
// carry a device credential.
//
//   - present is false when nothing for kudurru was presented: no header,
//     another scheme, or a bearer token that starts with neither kdd_ nor kde_.
//     A login of a proxy may be there. The caller treats the request as
//     anonymous.
//   - present is true and ok is false for a malformed credential: a kdd_ value of
//     the wrong shape, an enrollment token (kde_, which is never valid here), or
//     more than one Authorization header. The caller refuses the request and never
//     treats it as anonymous.
//   - ok is true for a well-formed credential; p.Form is FormHeader.
//
// The scheme is matched without case, the credential with case.
func FromAuthorization(values []string) (p Presented, present, ok bool) {
	token, present, single := bearerToken(values)
	if !present || !single {
		return Presented{}, present, false
	}
	if p, ok = FromHeaderValue(token); !ok {
		return Presented{}, true, false
	}
	return p, true, true
}

// TokenFromAuthorization reads an enrollment token from the values of the
// Authorization headers of an agent API request. present and ok mean the same
// as in FromAuthorization, with the roles exchanged: a device credential is
// present and not ok here. id and sum are those of ParseToken.
//
// A handler that accepts both, such as GET /hello, asks FromAuthorization first
// and then this function.
func TokenFromAuthorization(values []string) (id string, sum [sha256.Size]byte, present, ok bool) {
	token, present, single := bearerToken(values)
	if !present || !single {
		return "", sum, present, false
	}
	id, sum, ok = ParseToken(token)
	return id, sum, true, ok
}

// bearerToken returns the bearer token when it belongs to kudurru. single is
// false when several Authorization headers are present, which is malformed
// whatever they hold: the next reader could choose another one.
func bearerToken(values []string) (token string, present, single bool) {
	switch len(values) {
	case 0:
		return "", false, true
	case 1:
	default:
		return "", true, false
	}
	v := strings.TrimLeft(values[0], " \t")
	if len(v) <= len(bearer) || !strings.EqualFold(v[:len(bearer)], bearer) || (v[len(bearer)] != ' ' && v[len(bearer)] != '\t') {
		return "", false, true
	}
	token = strings.Trim(v[len(bearer):], " \t")
	if !strings.HasPrefix(token, headerPrefix) && !strings.HasPrefix(token, tokenPrefix) {
		return "", false, true
	}
	return token, true, true
}

// FromHeaderValue reads a bare agent credential, without the word Bearer: the
// value of the private PROXY protocol TLV 0xE2 (dev-docs/device-agent.md 5.13)
// or a credential in a file. ok is false for everything else, an enrollment token
// and a path credential included.
func FromHeaderValue(value string) (p Presented, ok bool) {
	if !wellFormed(value, headerPrefix, '_', HeaderLen, isBase64URL) {
		return Presented{}, false
	}
	return Presented{ID: strings.Clone(value[prefixLen : prefixLen+IDLen]), Sum: sum(value), Form: FormHeader}, true
}

// FromLabel reads a profile credential from the last path segment of a DNS over
// HTTPS URL, or from a client ID that an edge forwarded.
//
//   - shaped is true for kdd-, 12 ID characters, '-' and anything after it, in
//     any case. Such a label is never a client ID: it is a credential or a broken
//     one, and it must not be logged. A label in a TLS server name that is shaped
//     so is ignored, because a server name is sent in clear text.
//   - ok is true when it is also well formed; p.Form is FormPath.
//
// The ASCII letters of a label are lowered before it is read and hashed, as
// internal/clientid lowers every label, so both spellings are the same credential.
func FromLabel(label string) (p Presented, shaped, ok bool) {
	if len(label) < secretAt || !strings.EqualFold(label[:prefixLen], pathPrefix) {
		return Presented{}, false, false
	}
	label = lowerASCII(label)
	if !ValidID(label[prefixLen:prefixLen+IDLen]) || label[secretAt-1] != '-' {
		return Presented{}, false, false
	}
	if !wellFormed(label, pathPrefix, '-', PathLen, isBase32) {
		return Presented{}, true, false
	}
	return Presented{ID: strings.Clone(label[prefixLen : prefixLen+IDLen]), Sum: sum(label), Form: FormPath}, true, true
}

// lowerASCII lowers A to Z and nothing else. The Unicode mapping would be wrong
// for a value from the network that is read by position: it can shorten the string
// (the Kelvin sign has three bytes, its lower case k has one), and it would turn
// other characters into those of a credential.
func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// ParseToken reads a bare enrollment token. id is the token ID, which is the
// name of the DeviceToken object, and tokenSum the digest to compare with its
// stored one in constant time. ok is false for everything else, a device
// credential included.
func ParseToken(value string) (id string, tokenSum [sha256.Size]byte, ok bool) {
	if !wellFormed(value, tokenPrefix, '_', TokenLen, isBase64URL) {
		return "", tokenSum, false
	}
	return strings.Clone(value[prefixLen : prefixLen+IDLen]), sum(value), true
}

// Generate makes a new credential of form f from the system's random source.
// wire is the complete secret string, id its ID. It panics for an unknown form,
// which is a defect of the caller.
func Generate(f Form) (wire, id string) {
	id = NewID()
	switch f {
	case FormHeader:
		return headerPrefix + id + "_" + base64.RawURLEncoding.EncodeToString(random(secretBytes)), id
	case FormPath:
		return pathPrefix + id + "-" + lowerBase32.EncodeToString(random(pathBytes)), id
	}
	panic(fmt.Sprintf("devicecred: unknown form %d", f))
}

// NewToken makes a new enrollment token. wire is the complete secret string, id
// its ID.
func NewToken() (wire, id string) {
	id = NewID()
	return tokenPrefix + id + "_" + base64.RawURLEncoding.EncodeToString(random(secretBytes)), id
}

// NewID makes a random ID: 12 characters of a-z2-7, 60 bits.
func NewID() string {
	return lowerBase32.EncodeToString(random(8))[:IDLen]
}

// Hash is the stored digest of a credential or token: the SHA-256 of the
// complete string in lower-case hexadecimal.
func Hash(wire string) string {
	s := sum(wire)
	return hex.EncodeToString(s[:])
}

// ParseDigest reads a digest in the form of Hash. ok is false for another
// length, another alphabet and upper case.
func ParseDigest(s string) (digest [sha256.Size]byte, ok bool) {
	if len(s) != hex.EncodedLen(len(digest)) || strings.ToLower(s) != s {
		return digest, false
	}
	if _, err := hex.Decode(digest[:], []byte(s)); err != nil {
		return [sha256.Size]byte{}, false
	}
	return digest, true
}

// ValidID reports whether s has the form of a credential, device or token ID.
func ValidID(s string) bool {
	if len(s) != IDLen {
		return false
	}
	for i := range len(s) {
		if !isBase32(s[i]) {
			return false
		}
	}
	return true
}

// wellFormed checks prefix, ID, separator, length and alphabet. It does not look
// at the two unused bits of the last base64 character: such a value is well
// formed, has another digest and is therefore an unknown credential, which is
// also what an edge that checks only the alphabet makes of it.
func wellFormed(s, prefix string, separator byte, length int, alphabet func(byte) bool) bool {
	if len(s) != length || s[:prefixLen] != prefix || !ValidID(s[prefixLen:prefixLen+IDLen]) || s[secretAt-1] != separator {
		return false
	}
	for i := secretAt; i < len(s); i++ {
		if !alphabet(s[i]) {
			return false
		}
	}
	return true
}

// sum hashes a value of at most HeaderLen bytes without an allocation; this runs
// once per query of a device.
func sum(s string) [sha256.Size]byte {
	var buf [HeaderLen]byte
	if len(s) > len(buf) {
		return sha256.Sum256([]byte(s))
	}
	return sha256.Sum256(buf[:copy(buf[:], s)])
}

func random(n int) []byte {
	b := make([]byte, n)
	// crypto/rand.Read never returns an error: it ends the process when the
	// system has no random source.
	_, _ = rand.Read(b)
	return b
}

func isBase32(c byte) bool { return c >= 'a' && c <= 'z' || c >= '2' && c <= '7' }

func isBase64URL(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}
