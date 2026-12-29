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

type Binding struct {
	Provider, Subscription, Event string
	Parameters                    Fields
}

func ParseBinding(data []byte) (Binding, error) {
	var b Binding
	m, err := DecodeFields(data)
	if err != nil {
		return b, err
	}
	b.Provider, _ = m["provider_id"].(string)
	b.Subscription, _ = m["subscription_id"].(string)
	b.Event, _ = m["event_name"].(string)
	b.Parameters, _ = m["event_parameters"].(Fields)
	if b.Provider == "" || b.Subscription == "" || b.Event == "" || m["event_parameters"] != nil && b.Parameters == nil {
		return b, ErrEvent
	}
	return b, nil
}

// Event node parameters are constants. Legacy entries removed from the
// current event declaration resolve to null.
func (b Binding) Resolve(event Fields) (Fields, error) {
	raw, _ := event["parameters"].([]any)
	declared := map[string]bool{}
	for _, param := range raw {
		item, _ := param.(Fields)
		name, _ := item["name"].(string)
		if name == "" {
			return nil, ErrEvent
		}
		declared[name] = true
	}
	out := Fields{}
	for name, value := range b.Parameters {
		if !declared[name] {
			out[name] = nil
			continue
		}
		spec, _ := value.(Fields)
		if _, exists := spec["value"]; !exists || spec["type"] != "constant" {
			return nil, ErrEvent
		}
		out[name] = spec["value"]
	}
	return out, nil
}
