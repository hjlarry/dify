package control

import (
	"encoding/json"
	"errors"
	"time"
)

type QuarantineResolutionInput struct {
	Tenant   string          `json:"tenant_id"`
	Kind     string          `json:"source_kind"`
	Source   string          `json:"source_id"`
	Version  int64           `json:"expected_row_version"`
	Operator string          `json:"resolved_by_operator"`
	Actor    string          `json:"resolved_by_account_id"`
	At       time.Time       `json:"resolved_at"`
	Evidence json.RawMessage `json:"evidence"`
	Proof    ResolutionProof `json:"-"`
}

type ResolutionProof struct {
	Schema     string    `json:"schema_version"`
	Key        string    `json:"legacy_key_id"`
	Remote     string    `json:"knowledge_space_id"`
	Control    string    `json:"control_space_id"`
	Credential string    `json:"dify_credential_id"`
	Revision   int64     `json:"dify_credential_revision"`
	Revoked    time.Time `json:"legacy_revoked_at"`
	Task       string    `json:"task_id"`
	Action     string    `json:"action"`
	State      string    `json:"resulting_state"`
	Watermark  int64     `json:"final_task_watermark"`
}

func (in *QuarantineResolutionInput) validate() error {
	if json.Unmarshal(in.Evidence, &in.Proof) != nil {
		return errInvalidInput
	}
	schema := "knowledge-fs-p8-general-resolution/v1"
	switch in.Kind {
	case "legacy_api_key":
		schema = "knowledge-fs-p8-credential-rotation/v1"
	case "task":
		schema = "knowledge-fs-p8-task-resolution/v1"
	}
	if in.Proof.Schema != schema {
		return errors.New("quarantine evidence does not match the source kind")
	}
	return nil
}

func (in QuarantineResolutionInput) CheckEvidence(disposition, remote string, watermark int64) error {
	p := in.Proof
	switch in.Kind {
	case "legacy_api_key":
		if p.Key != in.Source || p.Remote != remote || p.Revoked.After(in.At) {
			return errors.New("rotation evidence does not match the quarantined key")
		}
	case "task":
		if p.Task != in.Source || p.Watermark < watermark {
			return errors.New("task or final watermark conflicts with the inventory")
		}
		switch disposition {
		case "migratable":
			if p.Action == "migrate" && p.State == "migrated" {
				return nil
			}
		case "wait_for_completion":
			if p.Action == "wait" && (p.State == "completed" || p.State == "failed" || p.State == "canceled") {
				return nil
			}
		case "cancel":
			if p.Action == "cancel" && p.State == "canceled" {
				return nil
			}
		case "isolate":
			if p.Action == "isolate" && p.State == "isolated" {
				return nil
			}
		}
		return errors.New("task resolution contradicts its inventory classification")
	}
	return nil
}
