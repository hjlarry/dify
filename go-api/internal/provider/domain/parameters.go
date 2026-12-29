package domain

type DynamicParameter struct {
	Plugin     string      `json:"plugin_id"`
	Provider   string      `json:"provider"`
	Action     string      `json:"action"`
	Parameter  string      `json:"parameter"`
	Kind       string      `json:"provider_type"`
	Credential string      `json:"credential_id"`
	Values     Credentials `json:"credentials"`
}

type ParameterError struct{ Message string }

func (e *ParameterError) Error() string { return e.Message }
