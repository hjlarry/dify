package domain

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var (
	ErrTraceMissing    = identity.Reject(404, "trace_config_not_found", "Tracing configuration not found.")
	ErrTraceExists     = identity.Reject(409, "trace_config_already_exists", "A tracing configuration already exists for this provider.")
	ErrTraceConflict   = identity.Reject(409, "tracing_config_conflict", "Tracing configuration changed. Refresh and try again.")
	ErrTraceInvalid    = identity.Reject(400, "invalid_tracing_config", "The tracing configuration is invalid.")
	ErrTraceVerify     = identity.Reject(400, "tracing_config_verification_failed", "The tracing configuration could not be verified.")
	ErrTraceProcessing = identity.Reject(500, "tracing_config_processing_failed", "The tracing configuration could not be processed.")
)

// A revision holds the ciphertext, not the submitted form. Verify outside
// transactions and compare this revision again under the app lock on write.
type TraceConfig struct {
	ID, App, Provider string
	Encrypted         string `json:"-"`
	Active            bool
	Created, Updated  time.Time
}

func traceAddress(name string) (string, string) {
	if name == "langfuse" {
		return "host", "https://api.langfuse.com"
	}
	return "endpoint", "https://api.smith.langchain.com"
}

func traceBase(name string, values provider.Credentials) (string, error) {
	key, fallback := traceAddress(name)
	raw, exists := values[key]
	addr, ok := raw.(string)
	if exists && !ok {
		return "", ErrTraceInvalid
	}
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback, nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "https" && !(name == "langfuse" && u.Scheme == "http")) {
		return "", ErrTraceInvalid
	}
	return strings.TrimRight(addr, "/"), nil
}

// TraceSubmission keeps only editable fields. A saved key can be reused on
// the same destination, never on a replacement host, even for a partial edit.
func TraceSubmission(name string, form, old provider.Credentials) (provider.Credentials, error) {
	secrets := TraceSecrets(name)
	if len(secrets) == 0 {
		return nil, ErrTraceProvider
	}
	addr, err := traceBase(name, form)
	if err != nil {
		return nil, err
	}
	destination, _ := traceAddress(name)
	out := provider.Credentials{destination: addr}
	if name == "langsmith" {
		project := text(form["project"])
		if strings.TrimSpace(project) == "" || strings.ContainsAny(project, "\r\n\x00") {
			return nil, ErrTraceInvalid
		}
		out["project"] = project
	}
	before, err := traceBase(name, old)
	masked := old.Masked(secrets)
	for _, key := range secrets {
		raw, exists := form[key]
		value, ok := raw.(string)
		if exists && !ok {
			return nil, ErrTraceInvalid
		}
		if !exists || value == "" || value == text(masked[key]) {
			if err != nil || before != addr {
				return nil, ErrTraceInvalid
			}
			value = text(old[key])
		}
		if name == "langsmith" {
			value = strings.TrimSpace(value)
		}
		if strings.TrimSpace(value) == "" || value == provider.Hidden || strings.ContainsAny(value, "\r\n\x00") || key == "public_key" && strings.Contains(value, ":") {
			return nil, ErrTraceInvalid
		}
		out[key] = value
	}
	return out, nil
}

func traceDate(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.Format(time.DateTime)
	}
	return t.Format("2006-01-02 15:04:05.000000")
}

// TraceProjectURL returns a verified project link, not the fallback home
// page shown by Console when a provider has no project key.
func TraceProjectURL(name string, stored provider.Credentials) string {
	if key := text(stored["project_key"]); name == "langfuse" && key != "" {
		if host, err := traceBase(name, stored); err == nil {
			return host + "/project/" + url.PathEscape(key)
		}
		return ""
	}
	raw := text(stored["project_url"])
	if u, err := url.Parse(raw); err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") {
		return raw
	}
	return ""
}

// Present does not decrypt credentials. Use an allowlist for damaged legacy
// rows too, so an unknown field cannot turn into a credential disclosure.
func (r TraceConfig) Present() (View, error) {
	keys := TraceSecrets(r.Provider)
	if len(keys) == 0 {
		return nil, ErrTraceProvider
	}
	var stored provider.Credentials
	if json.Unmarshal([]byte(r.Encrypted), &stored) != nil || stored == nil {
		return nil, ErrTraceProcessing
	}
	configured := []string{}
	for _, key := range keys {
		if text(stored[key]) != "" {
			configured = append(configured, key)
		}
	}
	values := View{"project_url": nil}
	field, _ := traceAddress(r.Provider)
	host, err := traceBase(r.Provider, stored)
	if err == nil {
		values[field] = host
	}
	if r.Provider == "langsmith" {
		if project, ok := stored["project"].(string); ok {
			values["project"] = project
		}
	}
	if err == nil && len(configured) == len(keys) {
		if project := TraceProjectURL(r.Provider, stored); project != "" {
			values["project_url"] = project
		} else if r.Provider == "langfuse" {
			values["project_url"] = host
		}
	}
	return View{"id": r.ID, "app_id": r.App, "tracing_provider": r.Provider, "tracing_config": values,
		"configured_secrets": configured, "is_active": r.Active, "created_at": traceDate(r.Created), "updated_at": traceDate(r.Updated)}, nil
}

var ErrTraceForm = identity.Reject(422, "unprocessable_entity", "Invalid tracing request payload.")

type TraceForm struct {
	Provider string
	Config   provider.Credentials
	Activate bool
}

func traceFlag(body map[string]any, key string, fallback bool) (bool, bool) {
	v, ok := body[key]
	if !ok {
		return fallback, true
	}
	value, ok := coerceFormScalar(v, "boolean").(bool)
	return value, ok
}

func ParseTraceForm(body map[string]any) (TraceForm, error) {
	name, ok := body["tracing_provider"].(string)
	data := obj(body["tracing_config"])
	activate, valid := traceFlag(body, "activate", false)
	if !ok || data == nil || !valid {
		return TraceForm{}, ErrTraceForm
	}
	for _, v := range data {
		if _, ok := v.(string); v != nil && !ok {
			return TraceForm{}, ErrTraceForm
		}
	}
	return TraceForm{Provider: name, Config: data, Activate: activate}, nil
}

func ParseTracePolicy(body map[string]any) (TracePolicy, error) {
	enabled, ok := coerceFormScalar(body["enabled"], "boolean").(bool)
	content, validContent := traceFlag(body, "capture_content", false)
	agent, validAgent := traceFlag(body, "capture_agent", true)
	name, isString := body["tracing_provider"].(string)
	if !ok || !validContent || !validAgent || body["tracing_provider"] != nil && !isString || enabled && name == "" {
		return TracePolicy{}, ErrTraceForm
	}
	p := TracePolicy{Enabled: enabled, CaptureAgent: agent, CaptureContent: content}
	if isString {
		p.Provider = &name
	}
	return p, nil
}
