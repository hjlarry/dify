package domain

// The displayed request for input is distinct from the durable lifecycle.
func (s CallLogStatus) Display(target string) string {
	if target == "external" && s.Lifecycle == "running" && s.State != nil {
		switch *s.State {
		case "input-required":
			if s.StopRequested == nil {
				return "input_required"
			}
		case "auth-required":
			if s.StopRequested == nil || s.StopReason != nil && *s.StopReason == "external_auth_required" {
				return "authorization_required"
			}
		}
	}
	return s.Lifecycle
}

type CallLogAuthorization struct {
	Reason    string  `json:"reason"`
	Path      *string `json:"path"`
	Available bool    `json:"path_available"`
}

// A ledger entry, including one written by the classic worker, may carry a
// question. Only an explicitly retained and credential-free URL is clickable.
func ExternalLogAction(payload any) (string, any, *CallLogAuthorization) {
	body, _ := payload.(map[string]any)
	kind, _ := body["kind"].(string)
	question, ok := body["question"].(string)
	if !ok {
		return "needs_input", nil, nil
	}
	data := map[string]any{"kind": kind, "question": question}
	switch kind {
	case "input_required", "input_unavailable":
		return kind, data, nil
	case "authorization_required":
		available, ok := body["path_available"].(bool)
		if _, present := body["path_available"]; present && !ok {
			return "needs_input", nil, nil
		}
		raw, ok := body["authorization_url"].(string)
		if body["authorization_url"] != nil && !ok {
			return "needs_input", nil, nil
		}
		auth := &CallLogAuthorization{Reason: question}
		if path := CallLogURL(raw, false); available && path != "" {
			auth.Path = &path
			auth.Available = true
		}
		data["authorization_url"], data["path_available"] = auth.Path, auth.Available
		return kind, data, auth
	}
	return "needs_input", nil, nil
}
