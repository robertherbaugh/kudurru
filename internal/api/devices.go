package api

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/auth"
)

// The administration of managed devices (dev-docs/device-agent.md 8.1 and 8.2).
// This file has the types, the routes and the permission of each route; ee/devices
// implements Devices. No type here has a field for a digest or a stored secret.

// deviceIDPattern keeps an ID apart from the words that follow /devices/ in other
// routes (tokens, profiles, setup, own, activation, batch).
const deviceIDPattern = "^[a-z2-7]{12}$"

// DeviceLimits of the requests.
const (
	// MaxDeviceBatch is the number of items of one POST /devices/batch.
	MaxDeviceBatch = 500
	// DefaultDevicePage and MaxDevicePage bound ?limit= of GET /devices.
	DefaultDevicePage = 100
	MaxDevicePage     = 1000
)

// DeviceInfo is one device.
type DeviceInfo struct {
	ID              string                 `json:"id" doc:"12 characters of a-z and 2-7."`
	Name            string                 `json:"name" doc:"Unique slug; the query log and the Clients page show device:<name>."`
	DisplayName     string                 `json:"displayName"`
	Owner           string                 `json:"owner" doc:"User name or free text. A user sees and removes the devices that carry his name (GET /devices/own)."`
	Group           string                 `json:"group" doc:"ClientGroup as namespace/name."`
	State           string                 `json:"state" enum:"active,pending,disabled"`
	Kind            string                 `json:"kind" enum:"agent,profile" doc:"agent: runs the kudurru agent; profile: uses the DNS over HTTPS client of its system."`
	Platform        string                 `json:"platform" enum:"macos,windows,linux,other"`
	EnrolledAt      time.Time              `json:"enrolledAt"`
	EnrolledVia     string                 `json:"enrolledVia" doc:"token:<id>, browser, profile or file."`
	ApprovedBy      string                 `json:"approvedBy"`
	Credentials     []DeviceCredentialInfo `json:"credentials" nullable:"false"`
	UID             string                 `json:"uid"`
	ResourceVersion string                 `json:"resourceVersion"`
	// Status is null for a device that no node has seen since it was enrolled.
	Status *DeviceStatus `json:"status" required:"false" doc:"null for a device that no node has seen."`
}

// DeviceCredentialInfo is one credential of a device without its digest.
type DeviceCredentialInfo struct {
	ID        string    `json:"id"`
	Form      string    `json:"form" enum:"header,path"`
	CreatedAt time.Time `json:"createdAt"`
	// ExpiresAt is set on a credential that a rotation replaced.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// DeviceStatus is what the nodes know about a device: the newest sighting of all
// nodes and the newest report of the agent. The report is a claim of the device.
type DeviceStatus struct {
	LastSeen  time.Time `json:"lastSeen"`
	Address   string    `json:"address" doc:"Empty while devices.recordAddress is false."`
	Transport string    `json:"transport" doc:"doh or doh3; empty when only the agent API was used."`
	Node      string    `json:"node" doc:"The node that saw the device last."`

	AgentVersion string `json:"agentVersion" doc:"Empty, like all fields below, until the agent has reported; a native profile never does."`
	OSVersion    string `json:"osVersion"`
	// Protection and Reason hold values of deviceproto.Protection and Reason.
	Protection string     `json:"protection" doc:"protected, unprotected, blocked, portal, paused or trusted_network; empty without a report."`
	Reason     string     `json:"reason" doc:"Why the device is not protected; empty when it is."`
	Since      *time.Time `json:"since,omitempty" doc:"When protection got its present value."`
	Strict     string     `json:"strict" doc:"off, active or failed; empty without a report."`
	Endpoint   string     `json:"endpoint" doc:"ID of the devices.endpoints entry in use."`

	Endpoints []DeviceEndpointStatus `json:"endpoints" nullable:"false"`
	Gaps      []DeviceGap            `json:"gaps" nullable:"false" doc:"Periods without protection, oldest first."`
	Tamper    []DeviceTamper         `json:"tamper" nullable:"false" doc:"Events that worked against the agent, oldest first."`
}

// DeviceEndpointStatus is the last attempt of the agent at one endpoint.
type DeviceEndpointStatus struct {
	ID        string    `json:"id"`
	OK        bool      `json:"ok"`
	Reason    string    `json:"reason"`
	CheckedAt time.Time `json:"checkedAt"`
}

// DeviceGap is a period in which the device was not protected.
type DeviceGap struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"`
}

// DeviceTamper is one event that worked against the agent.
type DeviceTamper struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
}

// DeviceSeats says whether another device can be enrolled, to a user who may not
// read the license.
type DeviceSeats struct {
	Allowed bool `json:"allowed" doc:"A token can be created. False when the license covers no devices; true when only the number is used up."`
	InUse   int  `json:"inUse" doc:"Active and disabled devices."`
	Limit   int  `json:"limit" doc:"Devices the license covers; 0 means none."`
	// Reason is empty or one of the DeviceSeats constants.
	Reason string `json:"reason" doc:"Empty, no_license, expired, invalid, not_included or limit_reached."`
}

// The values of DeviceSeats.Reason.
const (
	DeviceSeatsNoLicense    = "no_license"
	DeviceSeatsExpired      = "expired"
	DeviceSeatsInvalid      = "invalid"
	DeviceSeatsNotIncluded  = "not_included"
	DeviceSeatsLimitReached = "limit_reached"
)

// DeviceNode says whether the status of one node is part of the answer.
type DeviceNode struct {
	Node  string `json:"node"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// DeviceList is GET /devices.
type DeviceList struct {
	Items      []DeviceInfo `json:"items" nullable:"false"`
	Continue   string       `json:"continue,omitempty" doc:"Opaque keyset token for the next page; empty on the last page."`
	Enrollment DeviceSeats  `json:"enrollment"`
	Nodes      []DeviceNode `json:"nodes" nullable:"false"`
	Partial    bool         `json:"partial" doc:"At least one node did not answer; the status of a device may be older than it says."`
	Took
}

// DeviceReply is one device as the body of an answer.
type DeviceReply struct {
	DeviceInfo
	Took
}

// DeviceUpdate is PATCH /devices/{id}. An absent field stays as it is.
type DeviceUpdate struct {
	UID             string  `json:"uid" minLength:"1" maxLength:"64" doc:"uid of the device that was read; 409 conflict when the ID now names another one."`
	ResourceVersion string  `json:"resourceVersion" minLength:"1" maxLength:"64" doc:"resourceVersion that was read; 409 conflict when the device changed since."`
	Name            *string `json:"name,omitempty" pattern:"^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$"`
	DisplayName     *string `json:"displayName,omitempty" maxLength:"128"`
	Owner           *string `json:"owner,omitempty" maxLength:"256"`
	Group           *string `json:"group,omitempty" maxLength:"317" doc:"namespace/name of an existing ClientGroup."`
	State           *string `json:"state,omitempty" enum:"active,disabled" doc:"A pending device becomes active only by approval."`
}

// DeviceApproval is POST /devices/{id}/approve. An absent field keeps the value of
// the token.
type DeviceApproval struct {
	UID   string  `json:"uid" minLength:"1" maxLength:"64"`
	Name  *string `json:"name,omitempty" pattern:"^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$"`
	Owner *string `json:"owner,omitempty" maxLength:"256"`
	Group *string `json:"group,omitempty" maxLength:"317"`
}

// The values of DeviceBatch.Action.
const (
	DeviceBatchApprove = "approve"
	DeviceBatchDisable = "disable"
	DeviceBatchEnable  = "enable"
	DeviceBatchRevoke  = "revoke"
	DeviceBatchMove    = "move"
)

// deviceBatchVerbs are the permissions an action needs besides devices.write.
var deviceBatchVerbs = map[string]string{DeviceBatchApprove: "approve", DeviceBatchRevoke: "delete"}

// DeviceBatch is POST /devices/batch.
type DeviceBatch struct {
	Action string            `json:"action" enum:"approve,disable,enable,revoke,move" doc:"approve also needs devices.approve, revoke also devices.delete."`
	Group  string            `json:"group,omitempty" maxLength:"317" doc:"Required for move, optional for approve, else absent."`
	Items  []DeviceBatchItem `json:"items" minItems:"1" maxItems:"500" nullable:"false"`
}

// DeviceBatchItem names one device.
type DeviceBatchItem struct {
	ID  string `json:"id" pattern:"^[a-z2-7]{12}$"`
	UID string `json:"uid" minLength:"1" maxLength:"64"`
}

// DeviceRemovalCode is GET /devices/{id}/removal-code.
type DeviceRemovalCode struct {
	Code string `json:"code" doc:"Two groups of five characters, typed at the device to stop or remove a protected agent."`
	Took
}

// DeviceTokenInfo is an enrollment token without its secret.
type DeviceTokenInfo struct {
	ID                 string     `json:"id"`
	Description        string     `json:"description"`
	Group              string     `json:"group"`
	Owner              string     `json:"owner"`
	CreatedBy          string     `json:"createdBy"`
	MaxUses            int        `json:"maxUses" doc:"0: no limit."`
	Uses               int        `json:"uses"`
	ExpiresAt          *time.Time `json:"expiresAt" nullable:"true" doc:"null: the token never expires."`
	RequireApproval    bool       `json:"requireApproval"`
	ReplaceSameMachine bool       `json:"replaceSameMachine"`
	Device             string     `json:"device" doc:"ID of the device that this token enrolls again; empty for a new device."`
}

// DeviceTokenList is GET /devices/tokens: every token, newest first.
type DeviceTokenList = List[DeviceTokenInfo]

// DeviceTokenNever is the DeviceTokenRequest.ExpiresIn of a token without an end.
const DeviceTokenNever = "never"

// DeviceTokenRequest is POST /devices/tokens. Every field is optional; the defaults
// suit one laptop that is enrolled within the hour. A pointer tells an absent field
// from an empty one: with Device set, group, owner, maxUses, requireApproval and
// replaceSameMachine must be absent, and a token without an end needs maxUses.
type DeviceTokenRequest struct {
	Description        string  `json:"description,omitempty" maxLength:"256"`
	Group              *string `json:"group,omitempty" maxLength:"317" doc:"Default devices.defaultGroup."`
	Owner              *string `json:"owner,omitempty" maxLength:"256"`
	MaxUses            *int    `json:"maxUses,omitempty" minimum:"0" maximum:"100000" doc:"Default 1; 0: no limit."`
	ExpiresIn          *string `json:"expiresIn,omitempty" maxLength:"32" doc:"A duration such as 1h (the default) or never, which needs maxUses."`
	RequireApproval    *bool   `json:"requireApproval,omitempty" doc:"Default false."`
	ReplaceSameMachine *bool   `json:"replaceSameMachine,omitempty" doc:"Remove the old record of the same machine when it enrolls. Default true for a token of one use, else false."`
	Device             string  `json:"device,omitempty" pattern:"^[a-z2-7]{12}$" doc:"Make a link that enrolls this existing device again. It uses no seat of the license."`
}

// DeviceTokenCreated is the answer of POST /devices/tokens and the only one that
// holds the secret.
type DeviceTokenCreated struct {
	DeviceTokenInfo
	Secret   string          `json:"secret" doc:"kde_...; shown only here."`
	Bundle   string          `json:"bundle" doc:"The enrollment link without its scheme; holds the secret."`
	Link     string          `json:"link" doc:"kudurru-agent://enroll#...; holds the secret."`
	Commands DeviceCommands  `json:"commands"`
	Warnings []DeviceWarning `json:"warnings" nullable:"false"`
	Took
}

// DeviceCommands are command lines that enroll a machine. Each holds the secret.
type DeviceCommands struct {
	Linux   string `json:"linux"`
	MacOS   string `json:"macos"`
	Windows string `json:"windows" doc:"For PowerShell as administrator."`
	MSI     string `json:"msi" doc:"For unattended installation; the link is then an argument that the process list shows."`
}

// DeviceWarning is a condition that does not stop a request.
type DeviceWarning struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

// Keys of DeviceWarning.
const (
	// DeviceWarnNoPublicEndpoint: devices that are away use the DNS of their network.
	DeviceWarnNoPublicEndpoint = "no_public_endpoint"
	// DeviceWarnInstanceNotSaved: devices.instance is empty while devices are on.
	DeviceWarnInstanceNotSaved = "instance_not_saved"
	// DeviceWarnClosedWithoutPublic: a group that answers nothing without the server
	// loses DNS away from home.
	DeviceWarnClosedWithoutPublic = "closed_without_public_endpoint"
)

// DeviceProfileRequest is POST /devices/profiles: a device that uses the DNS over
// HTTPS client of its system instead of the agent.
type DeviceProfileRequest struct {
	DisplayName string `json:"displayName" minLength:"1" maxLength:"128"`
	Group       string `json:"group,omitempty" maxLength:"317"`
	Owner       string `json:"owner,omitempty" maxLength:"256"`
	Platform    string `json:"platform" enum:"apple,windows"`
	Endpoint    string `json:"endpoint" pattern:"^[a-z0-9-]{1,32}$" doc:"ID of a devices.endpoints entry with trust webpki; 409 conflict for another one."`
}

// DeviceProfile is the answer of POST /devices/profiles and the only one that holds
// the credential. Apple devices get a file, Windows an address and instructions; the
// fields of the other kind are empty.
type DeviceProfile struct {
	Device        DeviceInfo `json:"device"`
	Filename      string     `json:"filename"`
	ContentType   string     `json:"contentType"`
	ContentBase64 string     `json:"contentBase64"`
	Template      string     `json:"template" doc:"DNS over HTTPS URL; holds the credential."`
	Addresses     []string   `json:"addresses" nullable:"false"`
	Instructions  string     `json:"instructions"`
	Took
}

// DeviceEndpointSetting is one entry of devices.endpoints as it is configured.
type DeviceEndpointSetting struct {
	ID        string   `json:"id" pattern:"^[a-z0-9-]{1,32}$"`
	DNS       string   `json:"dns" maxLength:"2048"`
	API       string   `json:"api,omitempty" maxLength:"2048"`
	Addresses []string `json:"addresses,omitempty" maxItems:"8"`
	Trust     string   `json:"trust,omitempty" enum:"auto,pin,webpki"`
	Scope     string   `json:"scope" enum:"lan,public"`
}

// The values of DeviceListenerState.State.
const (
	DeviceListenerOff       = "off"
	DeviceListenerListening = "listening"
	DeviceListenerFailed    = "failed"
)

// DeviceListenerState is the devices listener of the node that answers.
type DeviceListenerState struct {
	State   string `json:"state" enum:"off,listening,failed"`
	Address string `json:"address"`
	Error   string `json:"error"`
	HTTP3   bool   `json:"http3"`
}

// DeviceCandidate is a suggestion for the first endpoint, best first.
type DeviceCandidate struct {
	DNS    string `json:"dns"`
	Source string `json:"source" enum:"browser,interface" doc:"browser: the host name of this request; interface: an address of this node."`
}

// DeviceOutside is the proof that the public endpoint works: the last time that a
// verified device came from an address that is not private.
type DeviceOutside struct {
	LastSeen *time.Time `json:"lastSeen" nullable:"true"`
	Endpoint string     `json:"endpoint"`
}

// DeviceSetup is GET /devices/setup.
type DeviceSetup struct {
	Enabled       bool                    `json:"enabled"`
	Listener      DeviceListenerState     `json:"listener"`
	Endpoints     []DeviceEndpointSetting `json:"endpoints" nullable:"false"`
	Candidates    []DeviceCandidate       `json:"candidates" nullable:"false"`
	Pins          []string                `json:"pins" nullable:"false"`
	Enrollment    DeviceSeats             `json:"enrollment"`
	Warnings      []DeviceWarning         `json:"warnings" nullable:"false"`
	Outside       DeviceOutside           `json:"outside"`
	Bundle        string                  `json:"bundle" doc:"Link content without a secret, only while devices.enrollment.browser is on."`
	Instance      string                  `json:"instance" doc:"The identity in use: devices.instance, or the cluster ID of the store."`
	InstanceSaved bool                    `json:"instanceSaved" doc:"devices.instance is set; turning devices on saves it."`
	Took
}

// The values of DeviceCheckResult.Result.
const (
	DeviceCheckOK             = "ok"
	DeviceCheckWrongServer    = "wrong_server"
	DeviceCheckBadCertificate = "bad_certificate"
	DeviceCheckUnreachable    = "unreachable"
)

// DeviceCheckRequest is POST /devices/setup/check. Without endpoints the saved ones
// are checked.
type DeviceCheckRequest struct {
	Endpoints []DeviceEndpointSetting `json:"endpoints,omitempty" maxItems:"8"`
}

// DeviceCheckResult is what this node found at one endpoint.
type DeviceCheckResult struct {
	ID     string `json:"id"`
	Result string `json:"result" enum:"ok,wrong_server,bad_certificate,unreachable"`
	// Inconclusive is true for an unreachable public endpoint: many routers do not
	// let a machine inside reach the outside address.
	Inconclusive bool   `json:"inconclusive"`
	Hint         string `json:"hint,omitempty"`
}

// DeviceCheck is the answer of POST /devices/setup/check.
type DeviceCheck struct {
	Results []DeviceCheckResult `json:"results" nullable:"false"`
	Took
}

// DeviceActivationRequest carries the code that the agent shows.
type DeviceActivationRequest struct {
	Code string `json:"code" minLength:"8" maxLength:"16" doc:"For example 7QKM-2XPA; case, spaces and the hyphen do not matter."`
}

// DeviceActivation is what a person compares before confirming a code.
type DeviceActivation struct {
	Hostname  string    `json:"hostname"`
	Platform  string    `json:"platform" enum:"macos,windows,linux,other"`
	Address   string    `json:"address"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Took
}

// DeviceFilter selects devices for a page.
type DeviceFilter struct {
	State string // active, pending, disabled or empty for all
	Group string // namespace/name or empty
	Query string // part of ID, name, display name or owner, without case; or empty
	Limit int    // 1 to MaxDevicePage
	After string // the Next of the page before, or empty
}

// DevicePage is one page of devices in the order of their name.
type DevicePage struct {
	Items      []DeviceInfo
	Next       string // position for DeviceFilter.After, empty on the last page
	Enrollment DeviceSeats
	Nodes      []DeviceNode
	Partial    bool
}

// DeviceCaller is the signed-in principal of a request, as far as devices need it.
type DeviceCaller struct {
	// Name is the user name. It becomes createdBy and approvedBy, and it is the owner
	// that GET and DELETE /devices/own and an activation go by. Another kind of
	// principal has its kind before the name (ServiceAccount:ci), so that it never
	// equals a user.
	Name string
	// Key tells principals apart for the limit of code tries.
	Key string
	// Approver is true for a principal with devices.approve: a device it activates
	// needs no further approval.
	Approver bool
}

// DeviceError builds the *Error that an implementation of Devices returns. key is one
// of the keys that Devices names. hint may be empty, except with 501 and 503 unless it
// is a passing fault: such an answer says what the administrator can do
// (TestRefusalEmittersExplainThemselves cannot check it for this function). A
// retryAfter above 0 becomes the header Retry-After in whole seconds, rounded up.
func DeviceError(status int, key, message, hint string, retryAfter time.Duration) *Error {
	e := newError(status, key, message, hint)
	if retryAfter > 0 {
		e.GetHeaders().Set("Retry-After", strconv.Itoa(int((retryAfter+time.Second-1)/time.Second)))
	}
	return e
}

// Devices administers managed devices. ee/devices implements it over the store of
// the node. While Options.Devices is nil every operation answers 501
// not_implemented.
//
// The route has checked the permission of the table in dev-docs/device-agent.md 8.1
// (and BatchDevices the one of its action), the syntax of IDs, enums and lengths.
// The implementation checks the rest, and on SQLite the permission again inside the
// transaction. It returns *Error (DeviceError) with these keys: 400 invalid, 402 license_required
// (KeyLicense; the message names the numbers), 404 not_found, 409 conflict, 429
// rate_limited with Retry-After, 503 for a store that cannot commit. Any other error
// becomes 500 internal and its text reaches the caller, so it must not be used for an
// expected case.
//
// It writes the audit events of 8.4 in the transaction of the change, except for
// device.removal-code, which the route records. No secret goes into an error, a log
// or an audit event.
type Devices interface {
	// ListDevices merges the stored devices with the status of all nodes.
	ListDevices(context.Context, DeviceFilter) (*DevicePage, error)
	GetDevice(ctx context.Context, id string) (*DeviceInfo, error)
	// UpdateDevice changes names, owner, group or state. The node limit of the license
	// (CheckNodes) applies unless the only change is state disabled, because the
	// license middleware lets this route pass.
	UpdateDevice(ctx context.Context, id string, change DeviceUpdate) (*DeviceInfo, error)
	// RevokeDevice deletes the device in any state. It needs no license.
	RevokeDevice(ctx context.Context, id string) error
	// ApproveDevice makes a pending device active and takes a seat.
	ApproveDevice(ctx context.Context, id string, approval DeviceApproval, by DeviceCaller) (*DeviceInfo, error)
	// BatchDevices runs one action on all items, on SQLite in one commit. An item that
	// cannot be changed is an entry of Errors and does not stop the others. The node
	// limit applies unless the action is disable or revoke.
	BatchDevices(ctx context.Context, batch DeviceBatch, by DeviceCaller) (*Processed, error)
	// RemovalCode returns deviceproto.RemovalCode of an existing device.
	RemovalCode(ctx context.Context, id string) (string, error)

	// ListDeviceTokens returns every token, newest first.
	ListDeviceTokens(context.Context) ([]DeviceTokenInfo, error)
	// CreateDeviceToken checks the node limit and the devices feature, but not the
	// free seats; with Device set it checks neither. Without a configured endpoint it
	// answers 409 conflict.
	CreateDeviceToken(ctx context.Context, request DeviceTokenRequest, by DeviceCaller) (*DeviceTokenCreated, error)
	DeleteDeviceToken(ctx context.Context, id string) error
	// CreateDeviceProfile makes an active device of kind profile and takes a seat.
	CreateDeviceProfile(ctx context.Context, request DeviceProfileRequest, by DeviceCaller) (*DeviceProfile, error)

	// DeviceSetup describes this node and the settings. host is the host of the
	// request as the browser knows it, without the port, for Candidates; empty when
	// it is unknown.
	DeviceSetup(ctx context.Context, host string) (*DeviceSetup, error)
	// CheckDeviceSetup dials each endpoint from this node; nil means the saved ones.
	// It ends within 5 seconds and returns no address and no text of the other side.
	CheckDeviceSetup(ctx context.Context, endpoints []DeviceEndpointSetting) ([]DeviceCheckResult, error)

	// ListOwnDevices returns the devices whose owner is the caller.
	ListOwnDevices(ctx context.Context, by DeviceCaller) ([]DeviceInfo, error)
	// RemoveOwnDevice deletes one of them; 404 not_found for any other ID. It needs no
	// license.
	RemoveOwnDevice(ctx context.Context, id string, by DeviceCaller) error
	// LookupDeviceActivation and ActivateDevice share 10 tries per minute and caller.
	// Both answer 404 not_found for a wrong and for an expired code, and 409 conflict
	// while devices.enrollment.browser is off.
	LookupDeviceActivation(ctx context.Context, code string, by DeviceCaller) (*DeviceActivation, error)
	// ActivateDevice makes the caller the owner. The device is active afterwards and
	// takes a seat, or pending while devices.enrollment.requireApproval is on and the
	// caller is no approver.
	ActivateDevice(ctx context.Context, code string, by DeviceCaller) (*DeviceInfo, error)
}

type (
	deviceIDInput struct {
		ID string `path:"id" pattern:"^[a-z2-7]{12}$" maxLength:"12"`
	}
	deviceListInput struct {
		State    string `query:"state" enum:"active,pending,disabled"`
		Group    string `query:"group" maxLength:"317" doc:"ClientGroup as namespace/name."`
		Q        string `query:"q" maxLength:"256" doc:"Part of the ID, name, display name or owner."`
		Limit    int    `query:"limit" minimum:"1" maximum:"1000" default:"100"`
		Continue string `query:"continue" maxLength:"2048"`
	}
	// These two repeat ID: huma does not look into an embedded struct whose type is
	// not exported.
	deviceUpdateInput struct {
		ID   string `path:"id" pattern:"^[a-z2-7]{12}$" maxLength:"12"`
		Body DeviceUpdate
	}
	deviceApproveInput struct {
		ID   string `path:"id" pattern:"^[a-z2-7]{12}$" maxLength:"12"`
		Body DeviceApproval
	}
	deviceBatchInput      struct{ Body DeviceBatch }
	deviceTokenInput      struct{ Body DeviceTokenRequest }
	deviceProfileInput    struct{ Body DeviceProfileRequest }
	deviceActivationInput struct{ Body DeviceActivationRequest }
	// deviceCheckInput has a pointer as its body, so that a request without one
	// checks the saved endpoints.
	deviceCheckInput struct {
		Body *DeviceCheckRequest `required:"false"`
	}

	deviceListOutput        struct{ Body *DeviceList }
	deviceOutput            struct{ Body *DeviceReply }
	deviceRemovalCodeOutput struct{ Body *DeviceRemovalCode }
	deviceBatchOutput       struct{ Body *Processed }
	deviceTokensOutput      struct{ Body *DeviceTokenList }
	deviceTokenOutput       struct{ Body *DeviceTokenCreated }
	deviceProfileOutput     struct{ Body *DeviceProfile }
	deviceSetupOutput       struct{ Body *DeviceSetup }
	deviceCheckOutput       struct{ Body *DeviceCheck }
	deviceOwnOutput         struct{ Body *List[DeviceInfo] }
	deviceActivationOutput  struct{ Body *DeviceActivation }
)

// deviceSetupInput takes the host from the request.
type deviceSetupInput struct{ host string }

// Resolve implements huma.Resolver.
func (in *deviceSetupInput) Resolve(ctx huma.Context) []error {
	in.host = ctx.Host()
	return nil
}

// registerDevice is register for a device operation: without Options.Devices it
// answers 501 before the parameters and the body are looked at, after the checks of
// permission, static mode and follower role.
func registerDevice[I, O any](s *Server, op huma.Operation, p perm, h func(context.Context, *I) (*O, error)) {
	s.declare(&op, p)
	op.Middlewares = append(op.Middlewares, func(ctx huma.Context, next func(huma.Context)) {
		if s.opts.Devices == nil {
			s.writeHumaError(ctx, errNotImplemented("the administration of managed devices"))
			return
		}
		next(ctx)
	})
	addErrorResponses(&op, http.StatusPaymentRequired, http.StatusNotImplemented)
	huma.Register(s.api, op, h)
}

func (s *Server) registerDevices() {
	device := func(verb string) perm { return perm{resource: "devices", verb: verb} }
	// A zone-admin has devices.own, and only at the scope of its zones.
	own := perm{resource: "devices", verb: "own", anyScope: true}
	const tag = "devices"

	registerDevice(s, operation(http.MethodGet, "/devices", "listDevices", "Managed devices with their status", tag), device("read"), s.listDevices)
	registerDevice(s, operation(http.MethodGet, "/devices/{id}", "getDevice", "One managed device", tag), device("read"),
		func(ctx context.Context, in *deviceIDInput) (*deviceOutput, error) {
			return deviceAnswer(s.opts.Devices.GetDevice(ctx, in.ID))
		})
	registerDevice(s, operation(http.MethodPatch, "/devices/{id}", "updateDevice", "Rename a device, move it to another group or owner, disable or enable it", tag), device("write"),
		func(ctx context.Context, in *deviceUpdateInput) (*deviceOutput, error) {
			return deviceAnswer(s.opts.Devices.UpdateDevice(ctx, in.ID, in.Body))
		})
	revoke := operation(http.MethodDelete, "/devices/{id}", "revokeDevice", "Revoke a device", tag)
	revoke.Description = "Deletes the device. Its credential stops working on every node as soon as the node has the change; the agent then uses the DNS of its network or answers nothing, as its group says."
	registerDevice(s, withStatus(revoke, http.StatusNoContent), device("delete"),
		func(ctx context.Context, in *deviceIDInput) (*emptyOutput, error) {
			return &emptyOutput{}, s.opts.Devices.RevokeDevice(ctx, in.ID)
		})
	registerDevice(s, operation(http.MethodPost, "/devices/{id}/approve", "approveDevice", "Approve a pending device", tag), device("approve"),
		func(ctx context.Context, in *deviceApproveInput) (*deviceOutput, error) {
			return deviceAnswer(s.opts.Devices.ApproveDevice(ctx, in.ID, in.Body, s.deviceCaller(ctx)))
		})
	registerDevice(s, operation(http.MethodGet, "/devices/{id}/removal-code", "getDeviceRemovalCode", "Code that lets somebody at the device stop or remove a protected agent", tag), device("write"), s.getDeviceRemovalCode)
	registerDevice(s, operation(http.MethodPost, "/devices/batch", "batchDevices", "Approve, disable, enable, revoke or move many devices", tag), device("write"), s.batchDevices)

	registerDevice(s, operation(http.MethodGet, "/devices/tokens", "listDeviceTokens", "Enrollment tokens without their secrets", tag), device("read"),
		func(ctx context.Context, _ *struct{}) (*deviceTokensOutput, error) {
			items, err := s.opts.Devices.ListDeviceTokens(ctx)
			if err != nil {
				return nil, err
			}
			return &deviceTokensOutput{Body: newList(items, "")}, nil
		})
	create := operation(http.MethodPost, "/devices/tokens", "createDeviceToken", "Create an enrollment link; the secret is shown only here", tag)
	registerDevice(s, withStatus(create, http.StatusCreated), device("enroll"),
		func(ctx context.Context, in *deviceTokenInput) (*deviceTokenOutput, error) {
			out, err := s.opts.Devices.CreateDeviceToken(ctx, in.Body, s.deviceCaller(ctx))
			if err != nil {
				return nil, err
			}
			return &deviceTokenOutput{Body: out}, nil
		})
	registerDevice(s, withStatus(operation(http.MethodDelete, "/devices/tokens/{id}", "deleteDeviceToken", "Delete an enrollment token; enrolled devices stay", tag), http.StatusNoContent), device("enroll"),
		func(ctx context.Context, in *deviceIDInput) (*emptyOutput, error) {
			return &emptyOutput{}, s.opts.Devices.DeleteDeviceToken(ctx, in.ID)
		})
	profile := operation(http.MethodPost, "/devices/profiles", "createDeviceProfile", "Create a device that uses the DNS over HTTPS client of its system; the profile is shown only here", tag)
	registerDevice(s, withStatus(profile, http.StatusCreated), device("enroll"),
		func(ctx context.Context, in *deviceProfileInput) (*deviceProfileOutput, error) {
			out, err := s.opts.Devices.CreateDeviceProfile(ctx, in.Body, s.deviceCaller(ctx))
			if err != nil {
				return nil, err
			}
			return &deviceProfileOutput{Body: out}, nil
		})

	registerDevice(s, operation(http.MethodGet, "/devices/setup", "getDeviceSetup", "How devices reach this server", tag), device("read"),
		func(ctx context.Context, in *deviceSetupInput) (*deviceSetupOutput, error) {
			out, err := s.opts.Devices.DeviceSetup(ctx, hostOnly(in.host))
			if err != nil {
				return nil, err
			}
			return &deviceSetupOutput{Body: out}, nil
		})
	check := operation(http.MethodPost, "/devices/setup/check", "checkDeviceSetup", "Let this node call each address of this server as a device would", tag)
	check.Description = "Changes nothing. It needs settings.write because it makes the server open connections to the given addresses."
	registerDevice(s, check, perm{resource: "settings", verb: "write"},
		func(ctx context.Context, in *deviceCheckInput) (*deviceCheckOutput, error) {
			var endpoints []DeviceEndpointSetting
			if in.Body != nil {
				endpoints = in.Body.Endpoints
			}
			results, err := s.opts.Devices.CheckDeviceSetup(ctx, endpoints)
			if err != nil {
				return nil, err
			}
			if results == nil {
				results = []DeviceCheckResult{}
			}
			return &deviceCheckOutput{Body: &DeviceCheck{Results: results}}, nil
		})

	registerDevice(s, operation(http.MethodGet, "/devices/own", "listOwnDevices", "Devices of the signed-in user", tag), own,
		func(ctx context.Context, _ *struct{}) (*deviceOwnOutput, error) {
			items, err := s.opts.Devices.ListOwnDevices(ctx, s.deviceCaller(ctx))
			if err != nil {
				return nil, err
			}
			return &deviceOwnOutput{Body: newList(items, "")}, nil
		})
	registerDevice(s, withStatus(operation(http.MethodDelete, "/devices/own/{id}", "removeOwnDevice", "Revoke a device of the signed-in user", tag), http.StatusNoContent), own,
		func(ctx context.Context, in *deviceIDInput) (*emptyOutput, error) {
			return &emptyOutput{}, s.opts.Devices.RemoveOwnDevice(ctx, in.ID, s.deviceCaller(ctx))
		})
	registerDevice(s, operation(http.MethodPost, "/devices/activation/lookup", "lookupDeviceActivation", "The device that shows this code", tag), own,
		func(ctx context.Context, in *deviceActivationInput) (*deviceActivationOutput, error) {
			out, err := s.opts.Devices.LookupDeviceActivation(ctx, in.Body.Code, s.deviceCaller(ctx))
			if err != nil {
				return nil, err
			}
			return &deviceActivationOutput{Body: out}, nil
		})
	registerDevice(s, operation(http.MethodPost, "/devices/activation", "activateDevice", "Enroll the device that shows this code as the signed-in user's", tag), own,
		func(ctx context.Context, in *deviceActivationInput) (*deviceOutput, error) {
			return deviceAnswer(s.opts.Devices.ActivateDevice(ctx, in.Body.Code, s.deviceCaller(ctx)))
		})
}

func deviceAnswer(d *DeviceInfo, err error) (*deviceOutput, error) {
	if err != nil {
		return nil, err
	}
	return &deviceOutput{Body: &DeviceReply{DeviceInfo: *d}}, nil
}

func (s *Server) listDevices(ctx context.Context, in *deviceListInput) (*deviceListOutput, error) {
	after, err := decodeCursor(in.Continue)
	if err != nil {
		return nil, err
	}
	page, err := s.opts.Devices.ListDevices(ctx, DeviceFilter{State: in.State, Group: in.Group, Query: in.Q, Limit: in.Limit, After: after})
	if err != nil {
		return nil, err
	}
	out := &DeviceList{Items: page.Items, Continue: encodeCursor(page.Next), Enrollment: page.Enrollment, Nodes: page.Nodes, Partial: page.Partial}
	if out.Items == nil {
		out.Items = []DeviceInfo{}
	}
	if out.Nodes == nil {
		out.Nodes = []DeviceNode{}
	}
	return &deviceListOutput{Body: out}, nil
}

func (s *Server) batchDevices(ctx context.Context, in *deviceBatchInput) (*deviceBatchOutput, error) {
	if verb, ok := deviceBatchVerbs[in.Body.Action]; ok {
		if err := s.require(ctx, "devices", verb, clusterScope, ""); err != nil {
			return nil, err
		}
	}
	switch {
	case in.Body.Action == DeviceBatchMove && in.Body.Group == "":
		return nil, errInvalid("group: required for move")
	case in.Body.Action != DeviceBatchMove && in.Body.Action != DeviceBatchApprove && in.Body.Group != "":
		return nil, errInvalid("group: only for move and approve")
	}
	out, err := s.opts.Devices.BatchDevices(ctx, in.Body, s.deviceCaller(ctx))
	if err != nil {
		return nil, err
	}
	return &deviceBatchOutput{Body: out}, nil
}

// getDeviceRemovalCode records who read the code. The node that answers records it,
// because a follower answers too and has no writer transaction.
func (s *Server) getDeviceRemovalCode(ctx context.Context, in *deviceIDInput) (*deviceRemovalCodeOutput, error) {
	code, err := s.opts.Devices.RemovalCode(ctx, in.ID)
	s.recordAction(ctx, "device.removal-code", audit.Resource{Kind: "Device", Name: in.ID}, err, nil, nil)
	if err != nil {
		return nil, err
	}
	return &deviceRemovalCodeOutput{Body: &DeviceRemovalCode{Code: code}}, nil
}

// deviceCaller describes the principal of the request.
func (s *Server) deviceCaller(ctx context.Context) DeviceCaller {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return DeviceCaller{}
	}
	out := DeviceCaller{Name: p.Name, Key: string(p.Kind) + ":" + p.ID + ":" + p.Name, Approver: s.allowed(ctx, "devices", "approve", clusterScope)}
	if p.Kind != auth.KindUser {
		out.Name = string(p.Kind) + ":" + p.Name
	}
	return out
}

// hostOnly cuts the port from the host of a request and the brackets from an IPv6
// address.
func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.Trim(host, "[]")
}
