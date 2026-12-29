package domain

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
	Name        *string     `json:"name"`
	Parameters  Object      `json:"parameters"`
	Properties  Credentials `json:"properties"`
	Credentials Credentials `json:"credentials"`
}

func (p TriggerPatch) Empty() bool {
	return p.Name == nil && p.Parameters == nil && p.Properties == nil && p.Credentials == nil
}

func (p TriggerPatch) Apply(draft *TriggerDraft) {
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
