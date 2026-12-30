package usecase

import (
	_ "embed"
	"encoding/json"
	"github.com/google/uuid"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Verified against the release's product DTOs by reference/inventory.py.
//
//go:embed space_models.json
var modelSchemas []byte

type fieldNames struct {
	input     []string
	output    string
	timestamp bool
	omitEmpty bool
}

var productModels, productWireNames = compileProductModels()

func compileProductModels() (map[string]*jsonschema.Schema, map[*jsonschema.Schema]fieldNames) {
	const uri = "urn:dify:knowledge-fs"
	var spec domain.Object
	if err := json.Unmarshal(modelSchemas, &spec); err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(uri, spec); err != nil {
		panic(err)
	}
	schemas := map[string]*jsonschema.Schema{}
	wire := map[*jsonschema.Schema]fieldNames{}
	for key, def := range spec["$defs"].(domain.Object) {
		model := compiler.MustCompile(uri + "#/$defs/" + key)
		props, _ := def.(domain.Object)["properties"].(domain.Object)
		for name, field := range model.Properties {
			prop := props[name].(domain.Object)
			aliases, _ := prop["x-wire-names"].([]any)
			output, _ := prop["x-serialized"].(string)
			if output == "" {
				output = name
			}
			spec := fieldNames{output: output, timestamp: prop["format"] == "date-time", omitEmpty: prop["x-omit-empty"] == true}
			if choices, ok := prop["anyOf"].([]any); ok {
				for _, choice := range choices {
					if m, ok := choice.(domain.Object); ok && m["format"] == "date-time" {
						spec.timestamp = true
					}
				}
			}
			for _, alias := range aliases {
				spec.input = append(spec.input, alias.(string))
			}
			if len(spec.input) == 0 {
				spec.input = []string{name}
			}
			wire[field] = spec
		}
		schemas[key] = model
	}
	return schemas, wire
}

func productResponse(model string, row domain.Object) (domain.Object, error) {
	schema := productModels[model]
	if schema == nil {
		return nil, domain.ErrRetrieval
	}
	v, valid := projectModel(schema, row, 0)
	out, ok := v.(domain.Object)
	if !valid || !ok || schema.Validate(out) != nil {
		return nil, domain.ErrRetrieval
	}
	if strings.HasSuffix(model, "Response") {
		return renderModel(schema, out, false).(domain.Object), nil
	}
	return out, nil
}

// Resolve aliases only at declared DTO fields. An untyped dictionary (e.g.
// user metadata) stays exactly as supplied, including mixed-case nested keys.
func projectModel(s *jsonschema.Schema, v any, depth int) (any, bool) {
	if depth > 256 {
		return nil, false
	}
	if v == nil {
		return nil, true
	}
	if s.Ref != nil {
		return projectModel(s.Ref, v, depth)
	}
	// The release models represent optional objects and arrays as T | null.
	if len(s.AnyOf) == 2 && s.AnyOf[1].Types != nil && slices.Equal(s.AnyOf[1].Types.ToStrings(), []string{"null"}) {
		return projectModel(s.AnyOf[0], v, depth)
	}
	if choices := objectChoices(s); len(choices) > 0 {
		for _, option := range choices {
			if out, ok := projectModel(option, v, depth+1); ok && option.Validate(out) == nil {
				return out, true
			}
		}
		return nil, false
	}
	switch x := v.(type) {
	case domain.Object:
		if s.Properties == nil {
			// For maps of typed records (such as media variants), preserve the
			// caller's keys and project just the record under each key.
			if valueSchema, ok := s.AdditionalProperties.(*jsonschema.Schema); ok && valueSchema.Ref != nil && valueSchema.Ref.Properties != nil {
				out := make(domain.Object, len(x))
				for k, value := range x {
					item, ok := projectModel(valueSchema, value, depth+1)
					if !ok {
						return nil, false
					}
					out[k] = item
				}
				return out, true
			}
			return x, true
		}
		if s == productModels["KnowledgeFSGoldenQuestionResponse"] {
			x = goldenQuestionReply(x)
		}
		out := make(domain.Object, len(s.Properties))
		consumed := 0
		for name, field := range s.Properties {
			names := productWireNames[field].input
			var value any
			var found bool
			for _, k := range names {
				if value, found = x[k]; found {
					consumed++
					break
				}
			}
			if !found {
				if slices.Contains(s.Required, name) {
					return nil, false
				}
				if field.Default != nil {
					value = *field.Default
					if m, ok := value.(domain.Object); ok {
						value = maps.Clone(m)
					}
				}
			}
			if value != nil && productWireNames[field].timestamp {
				stamp, valid := productTimestamp(value)
				if !valid {
					return nil, false
				}
				value = stamp
			}
			item, ok := projectModel(field, value, depth+1)
			if !ok {
				return nil, false
			}
			out[name] = item
		}
		if s.AdditionalProperties == false && consumed != len(x) {
			return nil, false
		}
		if !normalizeProductModel(s, out) {
			return nil, false
		}
		return out, true
	case []any:
		if s.Items2020 == nil {
			return x, true
		}
		out := make([]any, len(x))
		for i, item := range x {
			y, ok := projectModel(s.Items2020, item, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = y
		}
		return out, true
	}
	return modelScalar(s, v)
}

// Bulk results may mix document rows with per-item errors. Scalar unions
// retain the caller's JSON type and are checked by schema validation.
func objectChoices(s *jsonschema.Schema) []*jsonschema.Schema {
	if len(s.AnyOf) > 1 && s.AnyOf[0].Ref != nil && s.AnyOf[1].Ref != nil {
		return s.AnyOf
	}
	return s.OneOf
}

func modelScalar(s *jsonschema.Schema, v any) (any, bool) {
	if s.Types == nil {
		return v, true
	}
	names := s.Types.ToStrings()
	if len(names) != 1 {
		return v, true
	}
	switch names[0] {
	case "boolean":
		return pyjson.InputBool(v)
	case "integer", "number":
		switch x := v.(type) {
		case bool:
			if x {
				return 1, true
			}
			return 0, true
		case json.Number:
			// JSON decimals and exponents reach Pydantic as floats. Only coerce
			// fields declared as integers and keep literal large integers exact.
			if names[0] == "integer" && (x == "-0" || strings.ContainsAny(x.String(), ".eE")) {
				n, err := x.Float64()
				if err != nil || n != math.Trunc(n) {
					return nil, false
				}
				if n == 0 {
					return json.Number("0"), true
				}
				return json.Number(strconv.FormatFloat(n, 'f', 0, 64)), true
			}
		case string:
			if names[0] == "integer" {
				n, err := pyjson.InputInteger(x)
				return n, err == nil
			}
			n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
		}
	}
	return v, true
}

// Serialization aliases are independent from accepted input names.
// The untyped leaves in provider parameters keep their original keys.
func serializeModel(s *jsonschema.Schema, v any) any { return renderModel(s, v, true) }

func renderModel(s *jsonschema.Schema, v any, omitNull bool) any {
	if v == nil {
		return nil
	}
	if s.Ref != nil {
		return renderModel(s.Ref, v, omitNull)
	}
	if len(s.AnyOf) == 2 && s.AnyOf[1].Types != nil && slices.Equal(s.AnyOf[1].Types.ToStrings(), []string{"null"}) {
		return renderModel(s.AnyOf[0], v, omitNull)
	}
	for _, option := range objectChoices(s) {
		if option.Validate(v) == nil {
			return renderModel(option, v, omitNull)
		}
	}
	switch x := v.(type) {
	case domain.Object:
		if s.Properties == nil {
			// Tidy document cards are typed values under dynamic document IDs.
			if child, ok := s.AdditionalProperties.(*jsonschema.Schema); ok && child.Ref != nil && child.Ref.Properties != nil {
				out := make(domain.Object, len(x))
				for name, value := range x {
					out[name] = renderModel(child, value, omitNull)
				}
				return out
			}
			return x
		}
		data := domain.Object{}
		for name, field := range s.Properties {
			if value, ok := x[name]; ok && (!omitNull || value != nil) {
				names := productWireNames[field]
				if list, ok := value.([]any); ok && names.omitEmpty && len(list) == 0 {
					continue
				}
				data[names.output] = renderModel(field, value, omitNull)
			}
		}
		return data
	case []any:
		if s.Items2020 == nil {
			return x
		}
		items := make([]any, len(x))
		for i, y := range x {
			items[i] = renderModel(s.Items2020, y, omitNull)
		}
		return items
	}
	return v
}

func productTimestamp(v any) (string, bool) {
	raw, _ := v.(string)
	switch x := v.(type) {
	case json.Number:
		raw = x.String()
	case float64:
		raw = strconv.FormatFloat(x, 'g', -1, 64)
	case int:
		raw = strconv.Itoa(x)
	}
	value, err := time.Parse(time.RFC3339Nano, raw)
	zone := "Z07:00"
	if err != nil {
		zone = ""
		value, err = time.Parse("2006-01-02T15:04:05", raw)
		if err != nil {
			value, err = time.Parse(time.DateOnly, raw)
		}
		if err != nil {
			epoch, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsInf(epoch, 0) || math.IsNaN(epoch) || math.Abs(epoch) > 253402300799999 {
				return "", false
			}
			if math.Abs(epoch) > 2e10 {
				epoch /= 1000
			}
			seconds, fraction := math.Modf(epoch)
			value = time.Unix(int64(seconds), int64(math.Round(fraction*1e6))*1000).UTC()
			if value.Year() < 1 || value.Year() > 9999 {
				return "", false
			}
			zone = "Z07:00"
		}
	}
	layout := "2006-01-02T15:04:05"
	if value.Nanosecond()/1000 != 0 {
		layout += ".000000"
	}
	return value.Format(layout + zone), true
}

func normalizeProductModel(s *jsonschema.Schema, row domain.Object) bool {
	switch s {
	case productModels["KnowledgeFSRetrievalCustomMetadataCondition"]:
		return validQueryCondition(row)
	case productModels["KnowledgeFSRetrievalMetadataFilters"]:
		return normalizeQueryFilters(row)
	case productModels["KnowledgeFSQueryImageReference"]:
		_, err := uuid.Parse(productText(row, "upload_file_id"))
		return err == nil
	case productModels["KnowledgeFSQueryCreatePayload"], productModels["KnowledgeFSAdmittedQueryRequest"], productModels["KnowledgeFSResearchTaskCreatePayload"], productModels["KnowledgeFSResearchTaskPlanPayload"]:
		text := productText(row, "query")
		images, _ := row["query_images"].([]any)
		if len(text) > 16384 || strings.TrimSpace(text) == "" && len(images) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, item := range images {
			image, _ := item.(domain.Object)
			id := productText(image, "upload_file_id")
			if id == "" || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	case productModels["KnowledgeFSSettingsPayload"]:
		if row["retrieval"] == nil {
			return row["embedding"] != nil
		}
		profile, _ := row["retrieval"].(domain.Object)
		rerank, _ := profile["rerank"].(domain.Object)
		return rerank["enabled"] == true && rerank["model"] != nil
	case productModels["KnowledgeFSTidySettingsPayload"]:
		return row["enabled"] != true || row["conflicts"] == false || row["acknowledge_token_usage"] == true
	case productModels["KnowledgeFSTidyFurtherAction"], productModels["KnowledgeFSTidyActionPayload"]:
		action := productText(row, "action")
		if (action == "disable_document" || action == "adopt") && productText(row, "document_id") == "" {
			return false
		}
		if (action == "adopt" || action == "undo") && row["also"] != nil {
			return false
		}
		if action == "adopt" {
			return strings.TrimSpace(productText(row, "replacement")) != ""
		}
		return row["replacement"] == nil
	case productModels["KnowledgeFSGoldenQuestionPayload"]:
		trimQuality(row, "annotation", "question", "evidence_text")
		return qualityStrings(row, "expected_evidence_ids") && qualityStrings(row, "tags")
	case productModels["KnowledgeFSGoldenQuestionBulkImportRowPayload"]:
		trimQuality(row, "question", "evidence")
		return qualityStrings(row, "tags")
	case productModels["KnowledgeFSGoldenQuestionEvidenceMatchPayload"]:
		trimQuality(row, "evidence")
		if !qualityStrings(row, "node_ids") {
			return false
		}
		return (row["evidence"] != nil) != (len(row["node_ids"].([]any)) > 0)
	case productModels["KnowledgeFSBadCaseCreatePayload"]:
		trimQuality(row, "reason")
		return qualityStrings(row, "tags")
	case productModels["KnowledgeFSBadCaseUpdatePayload"]:
		trimQuality(row, "reason")
	case productModels["KnowledgeFSQualityReplayPayload"]:
		return (row["golden_question_ids"] != nil) != (row["selection"] != nil)
	case productModels["KnowledgeFSDocumentReindexPayload"]:
		return (row["all"] == true) != (row["document_ids"] != nil)
	case productModels["KnowledgeFSLogicalDocumentListQuery"]:
		if q, ok := row["query"].(string); ok {
			q = strings.TrimSpace(q)
			if q == "" {
				row["query"] = nil
			} else {
				row["query"] = q
			}
		}
	case productModels["KnowledgeFSDocumentBatchDownloadPayload"]:
		ids, _ := row["document_ids"].([]any)
		seen := make(map[string]bool, len(ids))
		for i, v := range ids {
			id, ok := v.(string)
			id = strings.TrimSpace(id)
			if !ok || id == "" || seen[id] {
				return false
			}
			ids[i] = id
			seen[id] = true
		}
	case productModels["KnowledgeFSSourceCreatePayload"]:
		return row["connection_id"] == nil || row["credentials"] == nil
	case productModels["KnowledgeFSServiceSourceCreatePayload"]:
		metadata, _ := row["metadata"].(domain.Object)
		_, policy := metadata["syncPolicy"]
		return !policy
	case productModels["KnowledgeFSServiceSourceUpdatePayload"], productModels["KnowledgeFSSourceUpdatePayload"]:
		return validSourceEdit(row, s == productModels["KnowledgeFSServiceSourceUpdatePayload"])
	case productModels["KnowledgeFSSourceSyncPolicyPayload"], productModels["KnowledgeFSSourceEditSyncPolicyPayload"], productModels["KnowledgeFSDeferredSyncPolicyPayload"]:
		return (row["mode"] == "custom") == (row["custom_interval_seconds"] != nil)
	case productModels["KnowledgeFSOnlineDocumentWorkflowImportPayload"], productModels["KnowledgeFSOnlineDriveWorkflowImportPayload"]:
		return (row["source_update"] == nil) == (row["desired_sync_policy"] == nil)
	case productModels["KnowledgeFSCrawlImportPayload"]:
		if (row["source_update"] == nil) != (row["desired_sync_policy"] == nil) {
			return false
		}
		urls, _ := row["source_urls"].([]any)
		pages, _ := row["pages"].([]any)
		if pages != nil && (row["source_update"] != nil || len(pages) != len(urls)) {
			return false
		}
		for i, u := range urls {
			url, ok := u.(string)
			url = strings.TrimSpace(url)
			if !ok || url == "" || utf8.RuneCountInString(url) > 4096 {
				return false
			}
			if pages != nil {
				page, _ := pages[i].(domain.Object)
				if page["source_url"] != url {
					return false
				}
			}
			urls[i] = url
		}
		return true
	case productModels["KnowledgeFSPublicFailureResponse"], productModels["KnowledgeFSSourceCredentialTestResponse"], productModels["KnowledgeFSSourceWorkflowResponse"]:
		if s.Validate(row) != nil {
			return false
		}
	default:
		return true
	}
	switch s {
	case productModels["KnowledgeFSPublicFailureResponse"]:
		safe := domain.PublicProductFailure(row)
		if safe == nil {
			return false
		}
		row["message"] = safe["message"]
	case productModels["KnowledgeFSSourceWorkflowResponse"]:
		if failure, ok := row["failure"].(domain.Object); ok && row["state"] == "failed" {
			row["last_error_code"] = failure["code"]
		} else {
			row["failure"] = nil
			row["last_error_code"] = nil
		}
	case productModels["KnowledgeFSSourceCredentialTestResponse"]:
		if failure, ok := row["failure"].(domain.Object); ok && row["valid"] == false {
			row["code"], row["error"] = failure["code"], failure["message"]
		} else {
			row["failure"], row["error"], row["code"] = nil, nil, nil
		}
	}
	return true
}

func validSourceEdit(row domain.Object, service bool) bool {
	metadata, _ := row["metadata"].(domain.Object)
	if _, found := metadata["parameters"]; found {
		return false
	}
	if _, found := metadata["syncPolicy"]; found && service {
		return false
	}
	if row["selection"] != nil && row["sync_policy"] == nil {
		return false
	}
	params, _ := row["provider_parameters"].(domain.Object)
	for key := range params {
		if key == "" || utf8.RuneCountInString(key) > 255 {
			return false
		}
	}
	for _, key := range []string{"name", "metadata", "provider_parameters", "status", "uri", "selection", "sync_policy"} {
		if row[key] != nil {
			return true
		}
	}
	return false
}
