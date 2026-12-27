package deviceproto

import "net/http"

// ErrorKey names an error of the agent API (dev-docs/device-agent.md 5.10). A new
// key is not a new format: the agent treats a key it does not know by the HTTP
// status.
type ErrorKey string

// The keys.
const (
	ErrKeyInvalid            ErrorKey = "invalid"
	ErrKeyFormatUnsupported  ErrorKey = "format_unsupported"
	ErrKeyTokenInvalid       ErrorKey = "enrollment_token_invalid" // unknown ID or wrong secret, not told apart
	ErrKeyTokenExpired       ErrorKey = "enrollment_token_expired"
	ErrKeyTokenUsed          ErrorKey = "enrollment_token_used"
	ErrKeyDeviceUnknown      ErrorKey = "device_unknown"
	ErrKeyLicenseRequired    ErrorKey = "license_required" // message: LicenseMessage
	ErrKeyDevicePending      ErrorKey = "device_pending"
	ErrKeyDeviceUnconfirmed  ErrorKey = "device_unconfirmed" // the code of a browser enrollment is not used yet
	ErrKeyDeviceDisabled     ErrorKey = "device_disabled"
	ErrKeyDeviceExpired      ErrorKey = "device_expired"
	ErrKeyDeviceProtected    ErrorKey = "device_protected"
	ErrKeyCredentialConflict ErrorKey = "credential_conflict" //nolint:gosec // G101: an error key
	ErrKeyRotationNotDue     ErrorKey = "rotation_not_due"
	ErrKeyTooLarge           ErrorKey = "too_large"
	ErrKeyRateLimited        ErrorKey = "rate_limited" // with Retry-After
	ErrKeyReadOnly           ErrorKey = "read_only"    // a static node
	ErrKeyUnavailable        ErrorKey = "unavailable"
	ErrKeyGenerationPending  ErrorKey = "generation_pending"
	ErrKeyCompletionUnknown  ErrorKey = "completion_unknown"
	ErrKeyInternal           ErrorKey = "internal"
)

var errorStatus = map[ErrorKey]int{
	ErrKeyInvalid:            http.StatusBadRequest,
	ErrKeyFormatUnsupported:  http.StatusBadRequest,
	ErrKeyTokenInvalid:       http.StatusUnauthorized,
	ErrKeyTokenExpired:       http.StatusUnauthorized,
	ErrKeyTokenUsed:          http.StatusUnauthorized,
	ErrKeyDeviceUnknown:      http.StatusUnauthorized,
	ErrKeyLicenseRequired:    http.StatusPaymentRequired,
	ErrKeyDevicePending:      http.StatusForbidden,
	ErrKeyDeviceUnconfirmed:  http.StatusForbidden,
	ErrKeyDeviceDisabled:     http.StatusForbidden,
	ErrKeyDeviceExpired:      http.StatusForbidden,
	ErrKeyDeviceProtected:    http.StatusForbidden,
	ErrKeyCredentialConflict: http.StatusConflict,
	ErrKeyRotationNotDue:     http.StatusConflict,
	ErrKeyTooLarge:           http.StatusRequestEntityTooLarge,
	ErrKeyRateLimited:        http.StatusTooManyRequests,
	ErrKeyReadOnly:           http.StatusServiceUnavailable,
	ErrKeyUnavailable:        http.StatusServiceUnavailable,
	ErrKeyGenerationPending:  http.StatusServiceUnavailable,
	ErrKeyCompletionUnknown:  http.StatusServiceUnavailable,
	ErrKeyInternal:           http.StatusInternalServerError,
}

// Status is the HTTP status that belongs to the key, and 0 for an unknown key.
// 404 and 405 of the agent API have an empty body and no key.
func (k ErrorKey) Status() int { return errorStatus[k] }

// Final reports whether the agent gives up with this answer instead of repeating
// the same body (5.9.2, "Agent rules for repeating"). It is true for 400, 401, 402,
// 409, 413 and for read_only, and also for an unknown key with one of those
// statuses. device_unknown, device_pending and the two enroll cases with rules of
// their own (409, and 401 after an attempt with an unknown outcome) need more than
// this answer.
func Final(status int, key ErrorKey) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusConflict, http.StatusRequestEntityTooLarge:
		return true
	}
	return key == ErrKeyReadOnly
}

// ErrorBody is the body of an answer with a status of 400 and above, except for
// 404 and 405, whose body is empty. The agent reads it with DecodeError.
type ErrorBody struct {
	Error ErrorInfo `json:"error"`
}

// ErrorInfo is one error. The agent uses the status, Key and Message only.
type ErrorInfo struct {
	Key     ErrorKey `json:"key"`
	Message string   `json:"message"`
	Hint    string   `json:"hint,omitempty"`
}
