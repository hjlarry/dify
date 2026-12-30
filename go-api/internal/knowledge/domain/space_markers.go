package domain

import (
	"encoding/json"
)

// ImportMarker is scoped to a workflow. Keep an old policy verbatim when
// moving a marker, and validate it before applying it to the source.
type ImportMarker struct {
	Kind, Workflow string
	Preview        *string
	Policy         any
}

func ImportFor(metadata Object, key, run string) *ImportMarker {
	raw, _ := metadata[key].(Object)
	if run == "" || raw["workflowId"] != run {
		return nil
	}
	m := &ImportMarker{Workflow: run, Policy: raw["syncPolicy"]}
	if key == "initialImport" {
		if metadata["providerKind"] != "website" {
			return nil
		}
		m.Kind = "website-crawl-import"
		if _, ok := m.Policy.(Object); !ok {
			m.Policy = Object{"enabled": false, "mode": "manual"}
		}
		return m
	}
	m.Kind, _ = raw["kind"].(string)
	switch m.Kind {
	case "crawl-preview-selection", "website-crawl-import", "online-document-import", "online-drive-import":
	default:
		return nil
	}
	if preview, ok := raw["previewWorkflowId"].(string); ok {
		m.Preview = &preview
	}
	return m
}

func (m ImportMarker) Pending() Object {
	body := Object{"kind": m.Kind, "workflowId": m.Workflow, "syncPolicy": m.Policy}
	if m.Preview != nil {
		body["previewWorkflowId"] = *m.Preview
	}
	return body
}

func (m ImportMarker) Complete(revision int64) Object {
	body := m.Pending()
	body["state"] = "completed"
	body["policyRevision"] = revision
	return body
}

func (m ImportMarker) Failed(run Object) Object {
	body := m.Pending()
	if m.Preview == nil {
		body["previewWorkflowId"] = nil
	}
	failure, _ := run["failure"].(Object)
	body["state"], body["errorCode"], body["errorMessage"] = run["state"], run["last_error_code"], failure["message"]
	return body
}

// Import revisions and intervals must be JSON integers, including zero.
// A bool or a decimal number in stored metadata cannot stand in for one.
func SpaceRevisionValue(value any) (int64, bool) {
	var n int64
	switch v := value.(type) {
	case json.Number:
		var err error
		n, err = v.Int64()
		if err != nil {
			return 0, false
		}
	case int64:
		n = v
	case int:
		n = int64(v)
	default:
		return 0, false
	}
	return n, n >= 0
}

func (m ImportMarker) SyncPolicy() (Object, error) {
	raw, _ := m.Policy.(Object)
	for key := range raw {
		switch key {
		case "mode", "enabled", "customIntervalSeconds", "custom_interval_seconds":
		default:
			return nil, ErrProductRequest
		}
	}
	mode, _ := raw["mode"].(string)
	enabled, ok := raw["enabled"].(bool)
	interval, found := raw["customIntervalSeconds"]
	if !found {
		interval = raw["custom_interval_seconds"]
	}
	if !ok || mode != "manual" && mode != "interval" && mode != "custom" || (mode == "custom") != (interval != nil) {
		return nil, ErrProductRequest
	}
	body := Object{"mode": mode, "enabled": enabled}
	if interval != nil {
		seconds, ok := SpaceRevisionValue(interval)
		if !ok || seconds < 3600 || seconds > 2592000 {
			return nil, ErrProductRequest
		}
		body["customIntervalSeconds"] = seconds
	}
	return body, nil
}
