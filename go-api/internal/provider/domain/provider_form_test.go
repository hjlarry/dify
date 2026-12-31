package domain

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"
)

func TestModelCredentialConditions(t *testing.T) {
	isLLM := Object{"variable": "__model_type", "value": "llm"}
	isEmbedding := Object{"variable": "__model_type", "value": "text-embedding"}
	vision := Object{"variable": "vision", "value": "on"}
	p := Provider{Declaration: Object{"model_credential_schema": Object{"credential_form_schemas": []any{
		Object{"variable": "size", "type": "text-input", "required": false, "default": "2048"},
		Object{"variable": "size", "type": "text-input", "required": true, "show_on": []any{isLLM}},
		Object{"variable": "size", "type": "text-input", "required": false, "default": "512", "show_on": []any{isEmbedding}},
		Object{"variable": "vision", "type": "select", "required": false, "options": []any{Object{"value": "on"}}},
		Object{"variable": "detail", "type": "text-input", "max_length": json.Number("2"), "show_on": []any{isLLM, vision}},
		Object{"variable": "key", "type": "secret-input", "show_on": []any{isLLM}},
		Object{"variable": "key", "type": "secret-input", "show_on": []any{isEmbedding}},
		Object{"variable": "stream", "type": "switch", "required": false},
	}}}}
	fields, err := p.Fields(true)
	if err != nil {
		t.Fatal(err)
	}
	secrets := Secrets(fields)
	if !slices.Equal(secrets, []string{"key"}) {
		t.Fatal(secrets)
	}
	input := Credentials{"key": "sample", "vision": "on", "detail": "图像", "stream": "True", "__model_type": "llm", "unknown": "ignore"}
	got, err := ProviderForm(input, fields, "text-embedding")
	if err != nil || !maps.Equal(got, Credentials{"key": "sample", "size": "512", "vision": "on", "stream": true}) {
		t.Fatal(got, err)
	}
	if _, err := ProviderForm(input, fields, "llm"); !errors.Is(err, ErrValidation) {
		t.Fatal("required size defaulted", err)
	}
	input["size"], input["stream"] = "4096", "false"
	got, err = ProviderForm(input, fields, "llm")
	if err != nil || !maps.Equal(got, Credentials{"key": "sample", "size": "4096", "vision": "on", "detail": "图像"}) {
		t.Fatal(got, err)
	}
	if got.Masked(secrets)["key"] != "********************" || input["stream"] != "false" {
		t.Fatal("unmasked secret or changed input")
	}
	for key, bad := range map[string]any{"size": 12, "detail": "图像a", "vision": "invalid", "stream": "yes"} {
		next := maps.Clone(input)
		next[key] = bad
		if _, err := ProviderForm(next, fields, "llm"); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: %v", key, err)
		}
	}
}

func TestMalformedProviderConditions(t *testing.T) {
	for _, invalid := range []any{"bad", []any{Object{"variable": "x"}}, []any{Object{"value": "x"}}} {
		fields := []Field{{Key: "token", schema: Object{"show_on": invalid}}}
		if _, err := ProviderForm(Credentials{}, fields, "llm"); !errors.Is(err, ErrProtocol) {
			t.Fatal(invalid, err)
		}
	}
}
