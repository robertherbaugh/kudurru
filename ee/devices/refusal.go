package devices

import (
	"errors"
	"net/http"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// messages are the texts of the errors of the agent API (dev-docs/device-agent.md
// 5.10). They are fixed, because the caller is a machine that may not be signed in:
// no text holds a number, a name or a cause from inside the server.
var messages = map[deviceproto.ErrorKey]deviceproto.ErrorInfo{
	deviceproto.ErrKeyInvalid:            {Message: "the request is not valid"},
	deviceproto.ErrKeyFormatUnsupported:  {Message: "the header Kudurru-Agent-Format is missing or names a format this server does not support", Hint: "GET /hello lists the supported formats"},
	deviceproto.ErrKeyTokenInvalid:       {Message: "this enrollment link is not valid; ask for a new one"},
	deviceproto.ErrKeyTokenExpired:       {Message: "this enrollment link has expired; ask for a new one"},
	deviceproto.ErrKeyTokenUsed:          {Message: "this enrollment link was already used; ask for a new one"},
	deviceproto.ErrKeyDeviceUnknown:      {Message: "this device is not enrolled here"},
	deviceproto.ErrKeyLicenseRequired:    {Message: deviceproto.LicenseMessage},
	deviceproto.ErrKeyDevicePending:      {Message: "this device waits for its approval"},
	deviceproto.ErrKeyDeviceUnconfirmed:  {Message: "nobody has confirmed the code of this device yet"},
	deviceproto.ErrKeyDeviceDisabled:     {Message: "an administrator has disabled this device"},
	deviceproto.ErrKeyDeviceExpired:      {Message: "this credential was replaced and has expired"},
	deviceproto.ErrKeyDeviceProtected:    {Message: "this device can leave only through an administrator"},
	deviceproto.ErrKeyCredentialConflict: {Message: "this credential ID is already in use; make a new credential"},
	deviceproto.ErrKeyRotationNotDue:     {Message: "this credential does not have to be replaced yet"},
	deviceproto.ErrKeyTooLarge:           {Message: "the request is too large"},
	deviceproto.ErrKeyRateLimited:        {Message: "too many requests; try again later"},
	deviceproto.ErrKeyReadOnly:           {Message: "this server reads its devices from files and cannot change them", Hint: "ask the administrator for a link with a ready credential"},
	deviceproto.ErrKeyUnavailable:        {Message: "the server cannot answer this now; try again later"},
	deviceproto.ErrKeyGenerationPending:  {Message: "the change is stored and not in effect yet; send the same request again"},
	deviceproto.ErrKeyCompletionUnknown:  {Message: "the outcome is not known; send the same request again"},
	deviceproto.ErrKeyInternal:           {Message: "the server failed; try again later"},
}

// refusal is the answer with an error key.
func refusal(key deviceproto.ErrorKey) AgentResult {
	info, ok := messages[key]
	if !ok {
		key = deviceproto.ErrKeyInternal
		info = messages[key]
	}
	info.Key = key
	out := AgentResult{Status: key.Status(), Error: &info}
	if out.Status == http.StatusServiceUnavailable && key != deviceproto.ErrKeyReadOnly {
		out.RetryAfter = 5
	}
	return out
}

// isLicense reports whether an error of License says that the license is not enough;
// anything else is a fault.
func isLicense(err error) bool {
	return errors.Is(err, license.ErrFeature) || errors.Is(err, license.ErrDeviceLimit) || errors.Is(err, license.ErrNodeLimit)
}
