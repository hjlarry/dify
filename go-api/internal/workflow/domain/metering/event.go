// Package metering describes the E2B usage ledger independently of chat tokens.
package metering

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type Failure string

func (e Failure) Error() string { return string(e) }

const InvalidRequest Failure = "sandbox_usage_invalid_request"
const ImmutableStart Failure = "sandbox_metering_start_is_immutable"

type Scope struct {
	Enabled        bool
	Project, Start string
}

func (s Scope) Activation(project string) (time.Time, error) {
	if !s.Enabled {
		return time.Time{}, Failure("sandbox_metering_disabled")
	}
	s.Project = strings.TrimSpace(s.Project)
	if !ValidProject(s.Project) {
		return time.Time{}, Failure("sandbox_metering_project_not_configured")
	}
	if s.Project != project {
		return time.Time{}, Failure("sandbox_metering_project_not_allowed")
	}
	t, err := Timestamp(s.Start)
	if err != nil {
		return time.Time{}, Failure("sandbox_metering_start_not_configured")
	}
	if t.IsZero() || t.Nanosecond() != 0 {
		return time.Time{}, Failure("sandbox_metering_start_requires_whole_second")
	}
	return t, nil
}

func ValidProject(project string) bool {
	return project != "" && utf8.RuneCountInString(project) <= 128
}

type Event struct {
	ID        string         `json:"id"`
	Source    string         `json:"source"`
	Type      string         `json:"type"`
	Timestamp *string        `json:"timestamp"`
	Sandbox   *string        `json:"sandbox_id"`
	Execution *string        `json:"execution_id"`
	Payload   map[string]any `json:"payload"`
}

func (e Event) Valid() bool {
	return e.ID != "" && utf8.RuneCountInString(e.ID) <= 255 && e.Type != "" && utf8.RuneCountInString(e.Type) <= 96 &&
		(e.Source == "provider" || e.Source == "application") && e.Payload != nil &&
		(e.Sandbox == nil || utf8.RuneCountInString(*e.Sandbox) <= 128) && (e.Execution == nil || utf8.RuneCountInString(*e.Execution) <= 128)
}

type Delivery struct {
	Event
	Occurred, Started time.Time
	Canonical         map[string]any
	Hash              string
}

func Digest(payload map[string]any) (string, error) {
	raw, err := pyjson.CompactASCII(payload)
	if err != nil {
		return "", InvalidRequest
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

// Normalize keeps the raw payload as evidence while fingerprinting only the
// canonical fields. Late provider events may predate activation and still
// resolve a previously observed execution, so the ledger decides their scope.
func (e Event) Normalize(project string, start, now time.Time) (Delivery, error) {
	d := Delivery{Event: e}
	if !e.Valid() {
		return d, InvalidRequest
	}
	var err error
	if e.Source == "provider" {
		err = d.provider(project)
	} else {
		err = d.collector(start, now)
	}
	if err == nil && d.Canonical != nil {
		d.Hash, err = Digest(d.Canonical)
	}
	return d, err
}

func Timestamp(v any) (time.Time, error) {
	if v == nil {
		return time.Time{}, nil
	}
	s, ok := v.(string)
	if !ok {
		return time.Time{}, Failure("invalid_timestamp")
	}
	if len(s) > 10 && s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05Z07", "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil && t.Year() > 0 {
			_, offset := t.Zone()
			if offset <= -86400 || offset >= 86400 {
				break
			}
			return t.UTC().Truncate(time.Microsecond), nil
		}
	}
	for _, layout := range []string{time.DateOnly, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if _, err := time.Parse(layout, s); err == nil {
			return time.Time{}, Failure("timestamp_requires_timezone")
		}
	}
	return time.Time{}, Failure("invalid_timestamp")
}

func ISO(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	t = t.UTC().Truncate(time.Microsecond)
	if t.Nanosecond() != 0 {
		return t.Format("2006-01-02T15:04:05.000000Z")
	}
	return t.Format(time.RFC3339)
}

func pick(m map[string]any, keys ...string) any {
	for _, key := range keys {
		if m[key] != nil {
			return m[key]
		}
	}
	return nil
}

// Use JSON integers throughout. A float, boolean or numeric string cannot be
// substituted for provider resource counts or checkpoint progress.
func integer(v any, minimum int64) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		x, err := n.Int64()
		return x, err == nil && x >= minimum
	case int64:
		return n, n >= minimum
	case int:
		return int64(n), int64(n) >= minimum
	}
	return 0, false
}

func (d *Delivery) provider(project string) error {
	p := d.Payload
	data, _ := pick(p, "eventData", "event_data", "data").(map[string]any)
	execution, _ := data["execution"].(map[string]any)
	if pick(p, "sandboxTeamId", "sandbox_team_id") != project {
		return Failure("provider_project_mismatch")
	}
	sandbox := pick(p, "sandboxId", "sandbox_id")
	id := pick(p, "sandboxExecutionId", "sandbox_execution_id")
	if p["id"] != d.ID || p["type"] != d.Type || d.Sandbox != nil && *d.Sandbox != sandbox || d.Execution != nil && *d.Execution != id {
		return Failure("provider_envelope_mismatch")
	}
	for _, v := range []any{sandbox, id} {
		if v != nil {
			if s, ok := v.(string); !ok || s == "" || utf8.RuneCountInString(s) > 128 {
				return Failure("invalid_provider_identifier")
			}
		}
	}
	var err error
	if d.Occurred, err = Timestamp(p["timestamp"]); err != nil {
		return err
	}
	if d.Started, err = Timestamp(pick(execution, "started_at", "startedAt")); err != nil {
		return err
	}
	meta, _ := pick(data, "sandbox_metadata", "sandboxMetadata").(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	d.Canonical = map[string]any{"id": d.ID, "version": p["version"], "type": d.Type, "timestamp": ISO(d.Occurred),
		"sandbox_id": sandbox, "execution_id": id, "project_id": project, "template_id": pick(p, "sandboxTemplateId", "sandbox_template_id"),
		"template_build_id": pick(p, "sandboxBuildId", "sandbox_build_id"), "started_at": ISO(d.Started), "metadata": meta}
	for _, q := range []struct {
		field, key, alias string
		minimum           int64
	}{
		{"duration_ms", "execution_time", "executionTime", 0}, {"vcpu_count", "vcpu_count", "vcpuCount", 1}, {"memory_mib", "memory_mb", "memoryMb", 1},
	} {
		value := pick(execution, q.key, q.alias)
		if value != nil {
			if _, ok := integer(value, q.minimum); !ok {
				return Failure("invalid_provider_quantity")
			}
		}
		d.Canonical[q.field] = value
	}
	return nil
}
