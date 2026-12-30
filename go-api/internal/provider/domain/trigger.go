package domain

import (
	"context"
	"encoding/json"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrSubscriptionNotFound = identity.Reject(404, "trigger_subscription_not_found", "The trigger subscription does not exist in this workspace and provider.")
	ErrSubscriptionName     = identity.Reject(409, "trigger_subscription_name_conflict", "A trigger subscription with this name already exists for the provider.")
	ErrSubscriptionChanged  = identity.Reject(409, "trigger_subscription_changed", "The trigger subscription changed. Reload it before trying again.")
	ErrSubscriptionLimit    = identity.Reject(400, "trigger_subscription_limit_reached", "The maximum number of trigger subscriptions for this provider has been reached.")
	ErrSubscriptionProvider = identity.Reject(502, "trigger_subscription_provider_error", "The trigger provider could not complete the subscription operation.")
	ErrSubscriptionInvalid  = identity.Reject(400, "trigger_subscription_invalid", "The trigger subscription configuration or credentials are invalid.")
)

type TriggerRef struct{ Tenant, ID string }

// A refresh holds a single subscription's lease across both provider calls.
// Reload after rotating the credential before extending the subscription.
type TriggerRenewal interface {
	Ensure() error
	Load(context.Context) (TriggerSubscription, error)
	SaveCredentials(context.Context, string, int32) error
	SaveProperties(context.Context, string, int32) error
}

type TriggerMutation func(ctx context.Context, sub *TriggerSubscription, ensure func() error) error

// TriggerProvider has separate schemas for subscription credentials and
// properties supplied by the webhook provider.
type TriggerProvider ToolProvider

func (p TriggerProvider) Fields(kind string) ([]Field, error) {
	switch kind {
	case "properties":
		schema, _ := p.Declaration["subscription_schema"].([]any)
		return providerFields(schema)
	case "unauthorized":
		return nil, nil
	case "api-key", "oauth2", "client":
		constructor, _ := p.Declaration["subscription_constructor"].(Object)
		return providerFields(ToolProvider{Declaration: constructor}.Schema(kind))
	default:
		return nil, ErrCredentials
	}
}

func (p TriggerProvider) Event(name string) (Object, bool) {
	events, _ := p.Declaration["events"].([]any)
	for _, value := range events {
		event, _ := value.(Object)
		identity, _ := event["identity"].(Object)
		if name != "" && identity["name"] == name {
			return event, true
		}
	}
	return nil, false
}

// TriggerSubscription is the persisted workspace record. Credentials and
// webhook properties are still sealed when crossing the repository boundary.
type TriggerSubscription struct {
	ID, Tenant, Owner, Provider, Name, Endpoint string
	Kind, Visibility                            string
	Credentials, Properties                     string `json:"-"`
	Parameters                                  Object
	Expires, CredentialExpires                  int32
	Workflows                                   int64
}

// TriggerDraft uses the release's short-lived Redis builder representation.
// It is private to a single actor and must be masked before projection.
type TriggerDraft struct {
	ID                string      `json:"id"`
	Tenant            string      `json:"tenant_id"`
	Owner             string      `json:"user_id"`
	Provider          string      `json:"provider_id"`
	Endpoint          string      `json:"endpoint_id"`
	Name              *string     `json:"name"`
	Parameters        Object      `json:"parameters"`
	Properties        Credentials `json:"properties"`
	Credentials       Credentials `json:"credentials"`
	Kind              string      `json:"credential_type"`
	CredentialExpires *int32      `json:"credential_expires_at"`
	Expires           int32       `json:"expires_at"`
}

func (d TriggerDraft) Owned(sc Scope, provider ID, id string) bool {
	return id != "" && d.ID == id && d.Endpoint == id && d.Provider == provider.String() && d.Tenant == sc.Tenant && d.Owner == sc.Account
}

type TriggerPatch struct {
	CredentialExpires *int32      `json:"-"`
	Name              *string     `json:"name"`
	Parameters        Object      `json:"parameters"`
	Properties        Credentials `json:"properties"`
	Credentials       Credentials `json:"credentials"`
}

func (p TriggerPatch) Empty() bool {
	return p.Name == nil && p.Parameters == nil && p.Properties == nil && p.Credentials == nil
}

func (p TriggerPatch) Apply(draft *TriggerDraft) {
	if p.CredentialExpires != nil {
		draft.CredentialExpires = p.CredentialExpires
	}
	if p.Name != nil {
		draft.Name = p.Name
	}
	if p.Parameters != nil {
		draft.Parameters = p.Parameters
	}
	if p.Properties != nil {
		draft.Properties = p.Properties
	}
	if p.Credentials != nil {
		draft.Credentials = p.Credentials
	}
}

func TriggerKind(raw string) (string, error) {
	switch strings.ToLower(raw) {
	case "", "unauthorized":
		return "unauthorized", nil
	case "oauth", "oauth2":
		return "oauth2", nil
	case "api-key", "api_key":
		return "api-key", nil
	}
	return "", ErrInvalid
}

// 1.21.1 initializes only truthy constructor and property defaults.
func triggerDefaults(raw any) Object {
	rows, _ := raw.([]any)
	result := Object{}
	for _, v := range rows {
		p, _ := v.(Object)
		name, _ := p["name"].(string)
		if name == "" {
			continue
		}
		value := p["default"]
		switch x := value.(type) {
		case nil:
			continue
		case string:
			if x == "" {
				continue
			}
		case bool:
			if !x {
				continue
			}
		case float64:
			if x == 0 {
				continue
			}
		case json.Number:
			if n, _ := x.Float64(); n == 0 {
				continue
			}
		case []any:
			if len(x) == 0 {
				continue
			}
		case Object:
			if len(x) == 0 {
				continue
			}
		}
		result[name] = value
	}
	return result
}

func (p TriggerProvider) NewDraft(sc Scope, key, kind string) TriggerDraft {
	ctor, _ := p.Declaration["subscription_constructor"].(Object)
	expires := int32(-1)
	return TriggerDraft{ID: key, Endpoint: key, Tenant: sc.Tenant, Owner: sc.Account, Provider: p.ID.String(), Kind: kind,
		Credentials: Credentials{}, Properties: triggerDefaults(p.Declaration["subscription_schema"]), Parameters: triggerDefaults(ctor["parameters"]),
		Expires: -1, CredentialExpires: &expires}
}

func (d TriggerDraft) View(p TriggerProvider, endpoint string) (Object, error) {
	name := ""
	if d.Name != nil {
		name = *d.Name
	}
	kind, err := TriggerKind(d.Kind)
	if err != nil {
		return nil, err
	}
	creds := Credentials{}
	if p.Declaration["subscription_constructor"] != nil && kind != "unauthorized" {
		fields, err := p.Fields(kind)
		if err != nil {
			return nil, err
		}
		creds = d.Credentials.maskEdges(Secrets(fields), 4)
	}
	return Object{"id": d.ID, "name": name, "provider": d.Provider, "endpoint": endpoint,
		"parameters": d.Parameters, "properties": d.Properties, "credentials": creds, "credential_type": kind}, nil
}

type TriggerRegistration struct {
	Endpoint   string      `json:"endpoint"`
	Parameters Object      `json:"parameters"`
	Properties Credentials `json:"properties"`
	Expires    int32       `json:"expires_at"`
}

// A temporary webhook is a validation capability only. The callback must
// never receive the draft's credentials, account or constructor parameters.
type TriggerValidation struct {
	Endpoint   string `json:"endpoint_id"`
	Tenant     string `json:"tenant_id"`
	Provider   string `json:"provider_id"`
	Properties Object `json:"properties"`
	Expires    int32  `json:"expires_at"`
}

type TriggerLog struct {
	ID       string `json:"id"`
	Endpoint string `json:"endpoint"`
	Request  Object `json:"request"`
	Response Object `json:"response"`
	Created  string `json:"created_at"`
}

type TriggerValidationStore interface {
	TriggerValidation(context.Context, string) (*TriggerValidation, error)
	AppendTriggerLog(context.Context, TriggerLog) error
}
