package domain

import (
	"context"
	"time"
)

const (
	DeviceTTL          = 15 * time.Minute
	DevicePollInterval = 5 * time.Second
	DevicePending      = "pending"
	DeviceApproved     = "approved"
	DeviceDenied       = "denied"
)

var (
	ErrDeviceStateLost  = Reject(409, "state_lost", "Device state changed")
	ErrDeviceResolved   = Reject(409, "already_resolved", "Device authorization already resolved")
	ErrDeviceExpired    = Reject(400, "expired_token", "The device code has expired")
	ErrDeviceUnknown    = Reject(404, "expired_or_unknown", "Unknown or expired user code")
	ErrDevicePending    = Reject(400, "authorization_pending", "Waiting for approval")
	ErrDeviceSlow       = Reject(400, "slow_down", "Polling too quickly")
	ErrDeviceDenied     = Reject(400, "access_denied", "Authorization denied")
	ErrDeviceReplaced   = Reject(400, "approval_superseded", "A later authorization replaced this approval")
	ErrDeviceInProgress = Reject(409, "approve_in_progress", "Approval in progress")
	ErrDeviceUncertain  = Reject(503, "approval_outcome_unknown", "Could not confirm the approval")
	ErrDeviceClient     = Reject(400, "unsupported_client", "Unsupported device client")
)

type DeviceAccount struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}
type DeviceWorkspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}
type DevicePayload struct {
	Token      string            `json:"token"`
	Expires    string            `json:"expires_at"`
	Subject    string            `json:"subject_type"`
	Email      string            `json:"subject_email,omitempty"`
	Issuer     string            `json:"subject_issuer,omitempty"`
	Account    *DeviceAccount    `json:"account"`
	Workspaces []DeviceWorkspace `json:"workspaces"`
	Default    *string           `json:"default_workspace_id"`
	TokenID    string            `json:"token_id"`
}

// DeviceState matches the short-lived 1.21.1 Redis exchange. Marker
// identifies a transition. Only Payload.TokenID identifies the SQL row.
type DeviceState struct {
	Code     string         `json:"-"`
	UserCode string         `json:"user_code"`
	Client   string         `json:"client_id"`
	Label    string         `json:"device_label"`
	Status   string         `json:"status"`
	Marker   *string        `json:"token_id"`
	Created  string         `json:"created_at"`
	IP       string         `json:"created_ip"`
	LastPoll string         `json:"last_poll_at"`
	Payload  *DevicePayload `json:"poll_payload"`
}

func DeviceMarker(owner, tokenID string) string { return "transition:" + owner + ":" + tokenID }

type DeviceSessions interface {
	ConsumeDeviceAssertion(ctx context.Context, nonce string) (bool, error)
	ReserveDeviceApproval(ctx context.Context, nonce, owner string) (bool, error)
	ReleaseDeviceNonce(ctx context.Context, nonce, owner string) error
	StartDevice(ctx context.Context, client, label, ip string) (DeviceState, error)
	LookupDevice(ctx context.Context, userCode string) (*DeviceState, error)
	LoadDevice(ctx context.Context, code string) (*DeviceState, error)
	RecordDevicePoll(ctx context.Context, code string) (bool, error)
	ResolveDevice(ctx context.Context, code, owner string, payload *DevicePayload) error
	ConsumeDevice(ctx context.Context, code string) (*DeviceState, error)
	ClaimDeviceApproval(ctx context.Context, guard, owner string, ttl time.Duration) (bool, error)
	ReleaseDeviceApproval(ctx context.Context, guard, owner string) error
}

// DeviceToken and its rollback snapshot carry only the stored digest.
type DeviceToken struct {
	ID, Email, Issuer, Account, Client, Label, Prefix, Digest string
	Expires, Created, LastUsed, Revoked                       time.Time
}

type DeviceRotation struct {
	ID, Digest string
	Previous   *DeviceToken
}
