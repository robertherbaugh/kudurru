package deviceproto

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// The HKDF info strings of the keys that a server derives from its encryption key
// (KUDURRU_ENCRYPTION_KEY). InfoCA is the key of the derived certificate authority
// of the devices listener (7.2), made by internal/devicetls.
const (
	InfoCheck   = "kudurru/devices-check/v1"
	InfoRemoval = "kudurru/devices-removal/v1"
	InfoCA      = "kudurru/devices-ca/v1"
)

// CheckKey derives the 32-byte key of the check header from the encryption key:
// HKDF with SHA-256, no salt, info InfoCheck. Every node of a cluster gets the same
// key.
func CheckKey(encryptionKey []byte) []byte { return deriveKey(encryptionKey, InfoCheck) }

// RemovalKey derives the 32-byte key of the removal codes (5.12) in the same way
// with info InfoRemoval.
func RemovalKey(encryptionKey []byte) []byte { return deriveKey(encryptionKey, InfoRemoval) }

func deriveKey(encryptionKey []byte, info string) []byte {
	k, err := hkdf.Key(sha256.New, encryptionKey, nil, info, sha256.Size)
	if err != nil {
		// Only a length beyond 255 hashes, or FIPS mode with a key shorter than 112
		// bits, can fail; the encryption key has 32 bytes.
		panic("deviceproto: derive key: " + err.Error())
	}
	return k
}

// SignCheck makes the value of the header Kudurru-Check (5.9.1) for a call at now:
// "<unix time>.<nonce>.<mac>", where nonce is base64url of 16 random bytes and mac
// is base64url of HMAC-SHA256 over "<unix time>.<nonce>" with CheckKey.
func SignCheck(checkKey []byte, now time.Time) string {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce) // never fails, see crypto/rand
	return signCheck(checkKey, now, nonce)
}

func signCheck(checkKey []byte, now time.Time, nonce []byte) string {
	signed := strconv.FormatInt(now.Unix(), 10) + "." + base64.RawURLEncoding.EncodeToString(nonce)
	return signed + "." + base64.RawURLEncoding.EncodeToString(mac(checkKey, signed))
}

// VerifyCheck reports whether value is a check header that a node with the same
// key made at most 60 seconds before or after now. It opens GET /hello only.
func VerifyCheck(checkKey []byte, value string, now time.Time) bool {
	at := strings.LastIndexByte(value, '.')
	if at < 0 || len(value) > 128 {
		return false
	}
	signed := value[:at]
	got, err := base64.RawURLEncoding.Strict().DecodeString(value[at+1:])
	if err != nil || subtle.ConstantTimeCompare(got, mac(checkKey, signed)) != 1 {
		return false
	}
	stamp, nonce, ok := strings.Cut(signed, ".")
	unix, err := strconv.ParseInt(stamp, 10, 64)
	if !ok || err != nil || len(nonce) != base64.RawURLEncoding.EncodedLen(16) {
		return false
	}
	age := now.Unix() - unix
	return age >= -CheckSkewSeconds && age <= CheckSkewSeconds
}

func mac(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

// MachineHash is device.machine of an enrollment: the SHA-256 of
// "kudurru-device:<instance>:<machine ID of the operating system>" in hexadecimal.
// It differs per server, so two servers cannot match a laptop, and the raw machine
// ID never leaves the machine.
func MachineHash(instance, machineID string) string {
	sum := sha256.Sum256([]byte("kudurru-device:" + instance + ":" + machineID))
	return hex.EncodeToString(sum[:])
}

const removalHashPrefix = "v1$"

// RemovalCode is the code that lets somebody at the laptop stop or remove a
// protected agent (5.12), as shown to an administrator: two groups of five
// characters, such as YQTPC-WDH5Z. removalKey is RemovalKey.
func RemovalCode(removalKey []byte, deviceID string) string {
	code := removalCode(removalKey, deviceID)
	return code[:5] + "-" + code[5:]
}

func removalCode(removalKey []byte, deviceID string) string {
	return base32.StdEncoding.EncodeToString(mac(removalKey, "code:"+deviceID))[:10]
}

// RemovalCodeHash is policy.removalCodeHash of the device's config:
// "v1$<hex salt>$<hex SHA-256(salt + code)>". The salt is derived, not random, so
// that every node writes the same config.
func RemovalCodeHash(removalKey []byte, deviceID string) string {
	salt := mac(removalKey, "salt:"+deviceID)[:16]
	return removalHashPrefix + hex.EncodeToString(salt) + "$" + hex.EncodeToString(removalSum(salt, removalCode(removalKey, deviceID)))
}

func removalSum(salt []byte, code string) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(code))
	return h.Sum(nil)
}

// ValidRemovalCodeHash reports whether s has the form of RemovalCodeHash.
func ValidRemovalCodeHash(s string) bool {
	_, _, ok := parseRemovalHash(s)
	return ok
}

func parseRemovalHash(s string) (salt, sum []byte, ok bool) {
	rest, ok := strings.CutPrefix(s, removalHashPrefix)
	if !ok {
		return nil, nil, false
	}
	a, b, ok := strings.Cut(rest, "$")
	if !ok || len(a) != 32 || len(b) != 64 || !only(a, isHex) || !only(b, isHex) {
		return nil, nil, false
	}
	salt, errA := hex.DecodeString(a)
	sum, errB := hex.DecodeString(b)
	return salt, sum, errA == nil && errB == nil
}

// CheckRemovalCode is the offline check of the agent: input is what a person typed,
// in any case and with spaces and hyphens, hash is policy.removalCodeHash. The
// comparison runs in constant time. The caller allows 5 tries per hour.
func CheckRemovalCode(hash, input string) bool {
	salt, want, ok := parseRemovalHash(hash)
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare(removalSum(salt, plainCode(input)), want) == 1
}

// plainCode drops the separators that people type and converts to upper case.
func plainCode(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\u00a0' {
			return -1
		}
		return r
	}, strings.TrimSpace(s)))
}

// NewActivationCode makes the code of a browser enrollment (5.9.2): 8 characters of
// A-Z2-7, 40 random bits, without a separator. A server stores only its digest.
func NewActivationCode() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b) // never fails, see crypto/rand
	return base32.StdEncoding.EncodeToString(b)
}

// FormatActivationCode shows a code as two groups of four: 7QKM-2XPA.
func FormatActivationCode(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// ParseActivationCode reads what a person typed. Hyphen, spaces and case do not
// matter. code is the form of NewActivationCode, ready for ActivationDigest.
func ParseActivationCode(s string) (code string, ok bool) {
	code = plainCode(s)
	return code, len(code) == 8 && only(code, func(c byte) bool { return c >= 'A' && c <= 'Z' || c >= '2' && c <= '7' })
}

// ActivationDigest is what a server stores of a code: the SHA-256 of the 8
// characters in hexadecimal. The code is short; it is protected by its lifetime of
// 10 minutes and by the limit of 10 tries per minute and person.
func ActivationDigest(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}
