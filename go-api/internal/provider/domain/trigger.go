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
