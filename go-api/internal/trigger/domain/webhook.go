package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const (
	JSON      = "application/json"
	Form      = "application/x-www-form-urlencoded"
	Multipart = "multipart/form-data"
	Text      = "text/plain"
	Binary    = "application/octet-stream"
)

type Parameter struct {
	Name, Type string
	Required   bool
}

type Webhook struct {
	Method                string
	ContentType           string `json:"content_type"`
	Headers, Params, Body []Parameter
	Status                int    `json:"status_code"`
	Response              string `json:"response_body"`
}

var ErrHookConfig = errors.New("invalid webhook configuration")

func ParseWebhook(raw []byte) (Webhook, error) {
	hook := Webhook{Method: "GET", ContentType: JSON, Status: 200}
	if json.Unmarshal(raw, &hook) != nil || hook.Status < 200 || hook.Status > 599 {
		return hook, ErrHookConfig
	}
	hook.Method = strings.ToUpper(hook.Method)
	switch hook.Method {
	case "GET", "HEAD", "POST", "PATCH", "DELETE", "PUT":
	default:
		return hook, ErrHookConfig
	}
	switch hook.ContentType {
	case JSON, Form, Multipart, Text, Binary:
	default:
		return hook, ErrHookConfig
	}
	for i, fields := range [][]Parameter{hook.Headers, hook.Params, hook.Body} {
		for j, p := range fields {
			if p.Name == "" {
				return hook, ErrHookConfig
			}
			switch p.Type {
			case "":
				fields[j].Type = "string"
			case "string":
			case "number", "boolean":
				if i == 0 {
					return hook, ErrHookConfig
				}
			case "object", "array[string]", "array[number]", "array[boolean]", "array[object]", "file":
				if i != 2 {
					return hook, ErrHookConfig
				}
			default:
				return hook, ErrHookConfig
			}
		}
	}
	return hook, nil
}

type Fields = map[string]any

func (w Webhook) Reply() any {
	if w.Response == "" {
		return Fields{"status": "success", "message": "Webhook processed successfully"}
	}
	s := strings.TrimSpace(w.Response)
	if (strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{")) && json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	return Fields{"message": w.Response}
}

func (w Webhook) Validate(method, media string, headers, query, body Fields) error {
	if w.Method != method {
		return fmt.Errorf("HTTP method mismatch. Expected %s, got %s", w.Method, method)
	}
	if w.ContentType != media {
		return errtext.Errorf("Content-type mismatch. Expected %s, got %s", w.ContentType, media)
	}
	normalize := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	present := map[string]bool{}
	for key := range headers {
		present[normalize(key)] = true
	}
	for _, p := range w.Headers {
		if p.Required && !present[normalize(p.Name)] {
			return errtext.Errorf("Required header missing: %s", p.Name)
		}
	}
	if err := convertFields(w.Params, query, Form, "parameter"); err != nil {
		return err
	}
	if media == Text || media == Binary {
		return w.ValidateRawBody(body, media)
	}
	return convertFields(w.Body, body, media, "body parameter")
}

func (w Webhook) ValidateRawBody(body Fields, media string) error {
	for _, p := range w.Body {
		if p.Required && (body["raw"] == nil || body["raw"] == "") {
			return errtext.Errorf("Required body content missing for %s request", media)
		}
	}
	return nil
}

func convertFields(params []Parameter, values Fields, media, where string) error {
	for _, p := range params {
		if media == Multipart && p.Type == "file" {
			delete(values, p.Name)
			continue
		}
		value, present := values[p.Name]
		if !present {
			if p.Required {
				return errtext.Errorf("Required %s missing: %s", where, p.Name)
			}
			continue
		}
		var err error
		if media == JSON {
			if !jsonType(p.Type, value) {
				label := p.Type
				if element, array := arrayType(p.Type); array {
					label = "array of " + element + "s"
				}
				err = errtext.Errorf("Expected %s, got %s", label, pythonType(value))
			}
		} else {
			raw, _ := value.(string)
			values[p.Name], err = formValue(p, raw)
		}
		if err != nil {
			return fmt.Errorf("Parameter '%s' validation failed: %w", p.Name, err)
		}
	}
	return nil
}

func formValue(p Parameter, raw string) (any, error) {
	switch p.Type {
	case "string":
		return raw, nil
	case "boolean":
		switch strings.ToLower(raw) {
		case "true", "yes", "1":
			return true, nil
		case "false", "no", "0":
			return false, nil
		}
	case "number":
		value := strings.TrimSpace(raw)
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			return n, nil
		}
		if n, err := strconv.ParseFloat(value, 64); err == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
			if math.Trunc(n) == n {
				// Decimal integers beyond int64 must not round through float64.
				if strings.Trim(value, "+-0123456789") == "" {
					digits := strings.TrimLeft(strings.TrimPrefix(strings.TrimPrefix(value, "+"), "-"), "0")
					if strings.HasPrefix(value, "-") {
						digits = "-" + digits
					}
					return json.Number(digits), nil
				}
				return json.Number(strconv.FormatFloat(n, 'f', 0, 64)), nil
			}
			return n, nil
		}
	default:
		return nil, errtext.Errorf("Unsupported type '%s' for form data parameter '%s'", p.Type, p.Name)
	}
	return nil, errtext.Errorf("Cannot convert '%s' to %s", raw, p.Type)
}

func arrayType(kind string) (string, bool) {
	return strings.TrimSuffix(strings.TrimPrefix(kind, "array["), "]"), strings.HasPrefix(kind, "array[")
}

func jsonType(kind string, value any) bool {
	if elem, array := arrayType(kind); array {
		list, ok := value.([]any)
		for _, item := range list {
			if !jsonType(elem, item) {
				return false
			}
		}
		return ok
	}
	switch v := value.(type) {
	case string:
		return kind == "string"
	case bool:
		return kind == "boolean"
	case json.Number:
		return kind == "number" && validNumber(v)
	case Fields:
		return kind == "object"
	}
	return false
}

func pythonType(value any) string {
	switch v := value.(type) {
	case string:
		return "str"
	case bool:
		return "bool"
	case []any:
		return "list"
	case Fields:
		return "dict"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return "float"
		}
		return "int"
	}
	return "NoneType"
}

func DecodeFields(raw []byte) (Fields, error) {
	var value Fields
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, errtext.New("Invalid JSON body")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil || value == nil {
		return nil, errtext.New("Invalid JSON body: expected an object")
	}
	if err := checkValues(value, 0); err != nil {
		return nil, err
	}
	return value, nil
}

// JSON integer tokens are exact. A floating-point exponent may be valid
// JSON syntax but still overflow the finite number range used by Dify.
func validNumber(n json.Number) bool {
	if !strings.ContainsAny(n.String(), ".eE") {
		return true
	}
	_, err := n.Float64()
	return err == nil
}

func checkValues(v any, depth int) error {
	if depth > 1000 {
		return errtext.New("Invalid JSON body: JSON nesting limit exceeded")
	}
	switch x := v.(type) {
	case json.Number:
		if !validNumber(x) {
			return errtext.New("Invalid JSON body: JSON numbers must be finite")
		}
	case Fields:
		for _, e := range x {
			if err := checkValues(e, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := checkValues(e, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

type WebhookRoute struct {
	ID, Tenant, App, Workflow, Node string
	Debug                           bool
	Config                          Webhook
}

type Attachment struct {
	Media string
	Data  []byte
}

type Request struct {
	Method, Media        string
	Headers, Query, Body Fields
	Attachments          map[string]Attachment
}

var (
	ErrRateLimited = errors.New("trigger rate limited")
	ErrNoListener  = errors.New("no active debug listener")
)

type Node struct {
	ID   string
	Data json.RawMessage
}

func (n Node) Kind() string {
	var v struct{ Type string }
	if json.Unmarshal(n.Data, &v) != nil {
		return ""
	}
	return v.Type
}

func Nodes(graph string) (map[string]Node, error) {
	var data struct{ Nodes []Node }
	if err := json.Unmarshal([]byte(graph), &data); err != nil {
		return nil, err
	}
	out := make(map[string]Node, len(data.Nodes))
	for _, n := range data.Nodes {
		if _, duplicate := out[n.ID]; duplicate {
			return nil, ErrHookConfig
		}
		out[n.ID] = n
	}
	return out, nil
}

// NodeConfig selects only the endpoint's node from the chosen publication.
func NodeConfig(graph, id, kind string) (json.RawMessage, error) {
	nodes, err := Nodes(graph)
	if err != nil {
		return nil, err
	}
	n, ok := nodes[id]
	if !ok || n.Kind() != kind {
		return nil, ErrUnavailable
	}
	return n.Data, nil
}

func WebhookInputs(data Fields) Fields {
	return Fields{"webhook_data": data, "webhook_headers": data["headers"], "webhook_query_params": data["query_params"], "webhook_body": data["body"]}
}
