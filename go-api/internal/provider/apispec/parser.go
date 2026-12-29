package apispec

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Result struct {
	SchemaType  string            `json:"schema_type"`
	Description string            `json:"-"`
	Operations  []fields          `json:"parameters_schema"`
	Warning     map[string]string `json:"warning"`
	Credentials []fields          `json:"credentials_schema"`
}

func credentialForm() []fields {
	field := func(name, kind, value, en, zh string) fields {
		return fields{"type": kind, "name": name, "scope": nil, "required": name == "auth_type", "default": value, "options": nil,
			"multiple": false, "label": nil, "help": nil, "url": nil, "placeholder": translated(en, zh)}
	}
	auth := field("auth_type", "select", "none", "Select auth type", "选择认证方式")
	auth["options"] = []fields{{"value": "none", "label": translated("None", "无")}, {"value": "api_key", "label": translated("Api Key", "Api Key")}}
	header := field("api_key_header", "text-input", "api_key", "Enter api key header", "输入 api key header，如：X-API-KEY")
	header["help"] = translated("HTTP header name for api key", "HTTP 头部字段名，用于传递 api key")
	return []fields{auth, header, field("api_key_value", "text-input", "", "Enter api key", "输入 api key")}
}

func (doc object) server(env string, swagger bool) string {
	servers := doc.list("servers")
	if len(servers) == 0 {
		if !swagger || doc.text("host") == "" {
			return ""
		}
		scheme := "https"
		if schemes := doc.list("schemes"); len(schemes) > 0 && !slices.Contains(schemes, any("https")) {
			scheme, _ = schemes[0].(string)
		}
		return strings.TrimRight(scheme+"://"+doc.text("host")+doc.text("basePath"), "/")
	}
	selected, _ := servers[0].(object)
	if env != "" {
		for _, raw := range servers {
			server, _ := raw.(object)
			if server.text("env") == env {
				selected = server
				break
			}
		}
	}
	url := selected.text("url")
	vars := selected.child("variables")
	for _, name := range vars.names {
		if v, ok := vars.child(name).fields["default"]; ok {
			url = strings.ReplaceAll(url, "{"+name+"}", fmt.Sprint(v))
		}
	}
	return strings.TrimRight(url, "/")
}

var pathSymbols = regexp.MustCompile("[^a-zA-Z0-9_-]")

func (res *Result) operation(doc, raw object, server, path, method string) error {
	op := raw.copy()
	if res.SchemaType == "swagger" {
		if op.text("operationId") == "" {
			return ErrSchema
		}
		op = object{}
		for _, k := range []string{"operationId", "summary", "description"} {
			op.set(k, raw.text(k))
		}
		op.set("parameters", append([]any{}, raw.list("parameters")...))
		op.set("responses", raw.child("responses"))
		if body, ok := raw.fields["requestBody"]; ok {
			op.set("requestBody", body)
		}
	}
	parameters, err := doc.operationParameters(&op)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range parameters {
		name := p["name"].(string)
		if seen[name] {
			res.Warning["duplicated_parameter"] = "Parameter " + name + " is duplicated."
		}
		seen[name] = true
	}
	if _, ok := op.fields["operationId"]; !ok {
		op.set("operationId", cmp.Or(pathSymbols.ReplaceAllString(path, ""), "<root>")+"_"+method)
	}
	summary, ok := op.fields["description"]
	if !ok {
		summary = op.fields["summary"]
	}
	out, err := json.Marshal(op)
	if err != nil {
		return ErrSchema
	}
	res.Operations = append(res.Operations, fields{"server_url": server + path, "method": method, "summary": summary,
		"operation_id": op.fields["operationId"], "parameters": parameters, "author": "", "icon": nil, "openapi": json.RawMessage(out), "output_schema": fields{}})
	return nil
}

// Parse accepts JSON or YAML. Only plugin manifests may request an explicit
// second document, through the caller's bounded outbound client.
func Parse(raw, env string, fetch func(string) (string, error)) (Result, error) {
	doc, err := decode(raw)
	if err != nil {
		return Result{}, err
	}
	if api := doc.child("api"); len(doc.list("servers")) == 0 && api.text("type") == "openapi" && api.text("url") != "" {
		if fetch == nil {
			return Result{}, ErrSchema
		}
		spec, err := fetch(api.text("url"))
		if err != nil {
			return Result{}, err
		}
		result, err := Parse(spec, env, nil)
		result.SchemaType = "openai_plugin"
		return result, err
	}
	result := Result{SchemaType: "openapi", Warning: map[string]string{}, Operations: []fields{}, Credentials: credentialForm(), Description: doc.child("info").text("description")}
	swagger := strings.HasPrefix(fmt.Sprint(doc.fields["swagger"]), "2") || len(doc.list("servers")) == 0 && doc.text("host") != ""
	paths, ok := doc.fields["paths"].(object)
	server := doc.server(env, swagger)
	if !ok || server == "" || swagger && len(paths.names) == 0 {
		return Result{}, ErrSchema
	}
	if swagger {
		result.SchemaType = "swagger"
		if _, ok := doc.child("info").fields["description"]; !ok {
			result.Description = "Swagger"
		}
		var components object
		components.set("schemas", doc.child("definitions"))
		doc.set("components", components)
	}
	for _, path := range paths.names {
		item := paths.child(path)
		if swagger {
			for _, k := range item.names {
				item.set(strings.ToLower(k), item.fields[k])
			}
		}
		for _, method := range []string{"get", "post", "put", "delete", "patch", "head", "options", "trace"} {
			raw, present := item.fields[method]
			if !present {
				continue
			}
			operation, ok := raw.(object)
			if !ok || len(result.Operations) >= 100 {
				return Result{}, ErrSchema
			}
			if err := result.operation(doc, operation, server, path, method); err != nil {
				return Result{}, err
			}
		}
	}
	return result, nil
}
