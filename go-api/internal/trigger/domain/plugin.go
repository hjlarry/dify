package domain

import "errors"

var (
	ErrEndpoint        = errors.New("endpoint not found")
	ErrSubscription    = errors.New("failed to get subscription by endpoint")
	ErrProvider        = errors.New("trigger provider not found")
	ErrPluginResponse  = errors.New("invalid webhook request or plugin response")
	ErrEvent           = errors.New("plugin returned an undeclared trigger event")
	ErrInvocationLease = errors.New("trigger invocation no longer owned")
)

type Subscription struct {
	ID, Tenant, Provider, Endpoint, Owner, CredentialType string
	Credentials, Properties                               string `json:"-"`
	Parameters                                            Fields
	Expires, CredentialExpires                            int32
}

// Callback identifies the verified subscription and plugin version. The raw
// body is opaque, including any provider signature and exact query string.
type Callback struct {
	ID, Tenant, Subscription, Provider, Endpoint, Identifier, Session string
	Events                                                            []string
	Raw                                                               []byte `json:"-"`
	Payload                                                           Fields `json:"-"`
}

type PluginTask struct {
	Delivery
	Callback, Event, Lease string
	Interrupted            bool
}
