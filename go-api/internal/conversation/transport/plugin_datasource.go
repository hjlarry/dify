package transport

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func datasourcePayload(b fields) (knowledge.DatasourceInvocation, bool) {
	var call knowledge.DatasourceInvocation
	for key := range b {
		switch key {
		case "user_id", "tenant_id", "provider", "datasource", "datasource_type", "credential_id", "operation", "datasource_parameters", "page", "request":
		default:
			return call, false
		}
	}
	for key, maxLen := range map[string]int{"tenant_id": 512, "user_id": 512, "credential_id": 512, "provider": 768, "datasource": 256} {
		value, _ := b[key].(string)
		if value == "" || utf8.RuneCountInString(value) > maxLen {
			return call, false
		}
	}
	call.Provider = b["provider"].(string)
	call.Credential = b["credential_id"].(string)
	call.Name = b["datasource"].(string)
	call.Kind, _ = b["datasource_type"].(string)
	call.Operation, _ = b["operation"].(string)
	params, exists := b["datasource_parameters"]
	if !exists {
		params = fields{}
	}
	var ok bool
	call.Input, ok = params.(fields)
	if !ok {
		return call, false
	}
	page := call.Operation == provider.DocumentContent
	drive := call.Operation == provider.DriveBrowse || call.Operation == provider.DriveDownload
	if (b["page"] != nil) != page || (b["request"] != nil) != drive {
		return call, false
	}
	switch call.Operation {
	case provider.DatasourceValidate:
		switch call.Kind {
		case "online_document", "online_drive", "website_crawl", "local_file":
			return call, true
		}
	case provider.WebsiteCrawl:
		return call, call.Kind == "website_crawl"
	case provider.DocumentPages:
		return call, call.Kind == "online_document"
	case provider.DocumentContent:
		raw, _ := b["page"].(fields)
		call.Input = fields{}
		for _, key := range []string{"workspace_id", "page_id", "type"} {
			value, ok := raw[key].(string)
			if !ok {
				return call, false
			}
			call.Input[key] = value
		}
		return call, call.Kind == "online_document"
	case provider.DriveBrowse, provider.DriveDownload:
		call.Input, ok = b["request"].(fields)
		return call, ok && call.Kind == "online_drive"
	}
	return call, false
}

// Drive-specific validation happens inside the stream in the 1.21.1
// callback. A malformed drive request and a malformed envelope are distinct.
func driveInput(operation string, raw fields) (fields, bool) {
	bucket := raw["bucket"]
	if operation == provider.DriveDownload {
		id, ok := raw["id"].(string)
		switch v := bucket.(type) {
		case nil:
			bucket = ""
		case string:
		default:
			var out strings.Builder
			writeBucketValue(&out, v)
			bucket = out.String()
		}
		return fields{"id": id, "bucket": bucket}, ok
	}
	prefix, exists := raw["prefix"]
	if !exists {
		prefix = ""
	}
	if _, ok := prefix.(string); !ok {
		return nil, false
	}
	if _, ok := bucket.(string); !ok && bucket != nil {
		return nil, false
	}
	next := raw["next_page_parameters"]
	if _, ok := next.(fields); !ok && next != nil {
		return nil, false
	}
	limit, ok := pluginInt(raw, "max_keys", 20)
	return fields{"max_keys": limit, "prefix": prefix, "bucket": bucket, "next_page_parameters": next}, ok
}

func (a API) pluginDatasource(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	call, ok := datasourcePayload(b)
	if !ok {
		httpserver.WriteError(w, 400, "invalid_param", "Invalid datasource payload.")
		return
	}
	out := pluginStream{w}
	if call.Operation == provider.DriveBrowse || call.Operation == provider.DriveDownload {
		call.Input, ok = driveInput(call.Operation, call.Input)
		if !ok {
			_ = out.frame(nil, "Invalid drive request.")
			return
		}
	}
	ctx := r.Context()
	var writeErr error
	err := a.Service.Workflows.Knowledge.InvokeDatasource(ctx, actor.Tenant, actor.User, call, func(m fields) error {
		writeErr = out.send(m)
		return writeErr
	})
	if err != nil && ctx.Err() == nil && writeErr == nil {
		_ = out.frame(nil, "Datasource invocation failed.")
	}
}

// The 1.21.1 download request coerces non-string bucket values with str().
// Map order is no longer available after decode. Keep its rendering stable.
func writeBucketValue(out *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		out.WriteString("None")
	case json.Number:
		out.WriteString(v.String())
	case bool:
		if v {
			out.WriteString("True")
		} else {
			out.WriteString("False")
		}
	case string:
		out.WriteString(pyjson.Repr(v))
	case []any:
		out.WriteByte('[')
		for i, x := range v {
			if i > 0 {
				out.WriteString(", ")
			}
			writeBucketValue(out, x)
		}
		out.WriteByte(']')
	case fields:
		out.WriteByte('{')
		for i, key := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				out.WriteString(", ")
			}
			out.WriteString(pyjson.Repr(key))
			out.WriteString(": ")
			writeBucketValue(out, v[key])
		}
		out.WriteByte('}')
	}
}
