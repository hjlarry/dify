package control

import "encoding/json"

type CutoverSmokeResultsInput struct {
	Schema      string            `json:"schema_version"`
	Tenant      string            `json:"tenant_id"`
	Environment string            `json:"environment"`
	Operator    string            `json:"operator"`
	Actor       string            `json:"operator_account_id"`
	At          string            `json:"observed_at"`
	Checks      map[string]bool   `json:"checks"`
	Evidence    map[string]string `json:"evidence_references"`
}

// Stored evidence may come from a pre-upgrade workspace. Check the
// boolean values and the exact operation sets without input coercion.
func SmokePassed(raw []byte) bool {
	var in CutoverSmokeResultsInput
	expected := [...]string{"authorization", "list_spaces", "create_space", "query", "upload", "stream", "deletion"}
	if json.Unmarshal(raw, &in) != nil || in.Schema != "knowledge-fs-p8-cutover-smoke/v1" || in.Environment != "production" ||
		len(in.Checks) != len(expected) || len(in.Evidence) != len(expected) {
		return false
	}
	for _, name := range expected {
		if !in.Checks[name] || in.Evidence[name] == "" {
			return false
		}
	}
	return true
}
