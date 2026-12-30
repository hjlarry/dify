package adapter

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func sourceResponse(operation string, raw json.RawMessage) (domain.Object, error) {
	var in domain.Object
	if decode(raw, &in) != nil || in == nil {
		return nil, domain.ErrProtocol
	}
	switch operation {
	case domain.DocumentContent, domain.DriveDownload:
		return sourceMessage(operation, in)
	case domain.WebsiteCrawl:
		return crawlResponse(in)
	case domain.DriveBrowse, domain.DocumentPages:
		rows, ok := in["result"].([]any)
		if !ok {
			return nil, domain.ErrProtocol
		}
		for i, row := range rows {
			bucket, ok := row.(domain.Object)
			if !ok {
				return nil, domain.ErrProtocol
			}
			if operation == domain.DriveBrowse {
				bucket = driveBucket(bucket)
			} else {
				bucket = documentWorkspace(bucket)
			}
			if bucket == nil {
				return nil, domain.ErrProtocol
			}
			rows[i] = bucket
		}
		out := domain.Object{"result": rows}
		if operation == domain.DocumentPages {
			if !optionalStrings(in, "next_cursor") {
				return nil, domain.ErrProtocol
			}
			out["next_cursor"] = in["next_cursor"]
		}
		return out, nil
	}
	return nil, domain.ErrProtocol
}

// Include missing optional properties as null and drop plugin-only fields.
func sourceFields(row domain.Object, keys ...string) domain.Object {
	out := make(domain.Object, len(keys))
	for _, key := range keys {
		out[key] = row[key]
	}
	return out
}

func requiredStrings(row domain.Object, keys ...string) bool {
	for _, key := range keys {
		if _, ok := row[key].(string); !ok {
			return false
		}
	}
	return true
}

func optionalStrings(row domain.Object, keys ...string) bool {
	for _, key := range keys {
		if _, ok := row[key].(string); row[key] != nil && !ok {
			return false
		}
	}
	return true
}

func sourceInteger(value any) bool {
	n, ok := value.(json.Number)
	if !ok {
		return false
	}
	_, err := n.Int64()
	return err == nil
}

func documentWorkspace(row domain.Object) domain.Object {
	pages, ok := row["pages"].([]any)
	if !ok || !sourceInteger(row["total"]) || !optionalStrings(row, "workspace_id", "workspace_name", "workspace_icon", "next_cursor") {
		return nil
	}
	for i, item := range pages {
		page, _ := item.(domain.Object)
		_, hasChildren := page["has_children"].(bool)
		_, icon := page["page_icon"].(domain.Object)
		if !requiredStrings(page, "page_id", "page_name", "type", "last_edited_time") || !optionalStrings(page, "parent_id") ||
			!hasChildren && page["has_children"] != nil || !icon && page["page_icon"] != nil {
			return nil
		}
		pages[i] = sourceFields(page, "page_id", "page_name", "type", "last_edited_time", "has_children", "page_icon", "parent_id")
	}
	return sourceFields(row, "next_cursor", "workspace_id", "workspace_name", "workspace_icon", "total", "pages")
}

func driveBucket(row domain.Object) domain.Object {
	files, ok := row["files"].([]any)
	truncated, exists := row["is_truncated"]
	if !exists {
		truncated = false
	}
	if _, valid := truncated.(bool); !ok || !valid || !optionalStrings(row, "bucket") {
		return nil
	}
	if _, valid := row["next_page_parameters"].(domain.Object); !valid && row["next_page_parameters"] != nil {
		return nil
	}
	for i, item := range files {
		file, _ := item.(domain.Object)
		if !requiredStrings(file, "id", "name", "type") || !sourceInteger(file["size"]) {
			return nil
		}
		files[i] = domain.Object{"id": file["id"], "name": file["name"], "type": file["type"], "size": file["size"], "remote_metadata": driveMetadata(file["remote_metadata"])}
	}
	return domain.Object{"bucket": row["bucket"], "files": files, "is_truncated": truncated, "next_page_parameters": row["next_page_parameters"]}
}

var driveTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?(?:Z|[+-][0-9]{2}:[0-9]{2})$`)

// The version evidence returned by the plugin is not an arbitrary metadata
// bag. In particular, weak ETags cannot identify a byte-for-byte revision.
func driveMetadata(value any) domain.Object {
	raw, _ := value.(domain.Object)
	out := domain.Object{}
	for _, key := range []string{"version_id", "etag"} {
		s, _ := raw[key].(string)
		if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 1024 || strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			continue
		}
		if key == "version_id" && s == "null" || key == "etag" && strings.HasPrefix(strings.ToLower(s), "w/") {
			continue
		}
		out[key] = s
	}
	if stamp, _ := raw["modified_time"].(string); len(stamp) <= 64 && driveTimestamp.MatchString(stamp) {
		parsed, err := time.Parse(time.RFC3339Nano, stamp)
		_, offset := parsed.Zone()
		if err == nil && parsed.Year() > 0 && offset > -24*3600 && offset < 24*3600 {
			out["modified_time"] = stamp
		}
	}
	checksum, _ := raw["checksum"].(domain.Object)
	algorithm, _ := checksum["algorithm"].(string)
	digest, _ := checksum["value"].(string)
	if algorithm == "md5" && len(digest) == 32 || algorithm == "sha256" && len(digest) == 64 {
		if _, err := hex.DecodeString(digest); err == nil {
			out["checksum"] = domain.Object{"algorithm": algorithm, "value": strings.ToLower(digest)}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func crawlResponse(in domain.Object) (domain.Object, error) {
	value, ok := in["result"]
	if !ok {
		value = domain.Object{"status": ""}
	}
	row, _ := value.(domain.Object)
	if _, present := row["status"]; !present || !optionalStrings(row, "status") {
		return nil, domain.ErrProtocol
	}
	result := domain.Object{"status": row["status"], "total": 0, "completed": 0, "web_info_list": []any{}}
	for _, k := range []string{"total", "completed"} {
		if n, exists := row[k]; exists {
			if n != nil && !sourceInteger(n) {
				return nil, domain.ErrProtocol
			}
			result[k] = n
		}
	}
	if list, exists := row["web_info_list"]; exists {
		pages, ok := list.([]any)
		if !ok && list != nil {
			return nil, domain.ErrProtocol
		}
		for i, entry := range pages {
			page, _ := entry.(domain.Object)
			if !requiredStrings(page, "source_url", "content", "title", "description") {
				return nil, domain.ErrProtocol
			}
			pages[i] = sourceFields(page, "source_url", "content", "title", "description")
		}
		result["web_info_list"] = pages
	}
	return domain.Object{"result": result}, nil
}

func sourceMessage(operation string, in domain.Object) (domain.Object, error) {
	kind, exists := in["type"]
	if !exists {
		kind = "text"
	}
	meta, ok := in["meta"].(domain.Object)
	if !ok && in["meta"] != nil {
		return nil, domain.ErrProtocol
	}
	if operation == domain.DriveDownload && meta != nil {
		if bounded := driveMetadata(meta["remote_metadata"]); bounded != nil {
			meta["remote_metadata"] = bounded
		} else {
			delete(meta, "remote_metadata")
		}
	}
	message, exists := in["message"]
	if !exists {
		return nil, domain.ErrProtocol
	}
	out := domain.Object{"type": kind, "meta": meta, "message": nil}
	switch kind {
	case "text", "image", "link", "image_link", "binary_link", "json", "file", "blob", "blob_chunk", "log", "variable", "retriever_resources":
	default:
		return nil, domain.ErrProtocol
	}
	if message == nil {
		return out, nil
	}
	m, ok := message.(domain.Object)
	if !ok {
		return nil, domain.ErrProtocol
	}
	switch kind {
	case "file":
		out["message"] = domain.Object{"file_marker": "file_marker"}
	case "json":
		value, present := m["json_object"]
		if !present {
			value = m
			m = domain.Object{}
		}
		switch value.(type) {
		case domain.Object, []any:
		default:
			return nil, domain.ErrProtocol
		}
		suppress, ok := m["suppress_output"].(bool)
		if _, set := m["suppress_output"]; set && !ok {
			return nil, domain.ErrProtocol
		}
		out["message"] = domain.Object{"json_object": value, "suppress_output": suppress}
	case "blob", "blob_chunk":
		encoded, ok := m["blob"].(string)
		data, err := base64.StdEncoding.DecodeString(encoded)
		if !ok || err != nil {
			return nil, domain.ErrProtocol
		}
		part := domain.Object{"blob": data}
		if kind == "blob_chunk" {
			if _, ok := m["end"].(bool); !ok || !requiredStrings(m, "id") || !sourceInteger(m["total_length"]) || !sourceInteger(m["sequence"]) {
				return nil, domain.ErrProtocol
			}
			for _, key := range []string{"id", "sequence", "total_length", "end"} {
				part[key] = m[key]
			}
			if operation == domain.DocumentContent {
				if !utf8.Valid(data) {
					return nil, domain.ErrProtocol
				}
				part["blob"] = string(data)
			}
		}
		out["message"] = part
	case "variable":
		name, ok := m["variable_name"].(string)
		if _, exists := m["variable_value"]; !ok || !exists || name == "json" || name == "files" || name == "text" {
			return nil, domain.ErrProtocol
		}
		stream, ok := m["stream"].(bool)
		if _, exists := m["stream"]; exists && !ok {
			return nil, domain.ErrProtocol
		}
		if _, str := m["variable_value"].(string); stream && !str {
			return nil, domain.ErrProtocol
		}
		out["message"] = domain.Object{"variable_name": name, "variable_value": m["variable_value"], "stream": stream}
	case "log":
		if !requiredStrings(m, "label", "id", "status") || !optionalStrings(m, "parent_id", "error") {
			return nil, domain.ErrProtocol
		}
		switch m["status"] {
		case "start", "error", "success":
		default:
			return nil, domain.ErrProtocol
		}
		if _, ok := m["data"].(domain.Object); !ok {
			return nil, domain.ErrProtocol
		}
		metadata, ok := m["metadata"].(domain.Object)
		if !ok && m["metadata"] != nil {
			return nil, domain.ErrProtocol
		}
		if metadata == nil {
			metadata = domain.Object{}
		}
		log := sourceFields(m, "label", "id", "status", "parent_id", "error", "data")
		log["metadata"] = metadata
		out["message"] = log
	case "retriever_resources":
		if _, ok := m["retriever_resources"].([]any); !ok || !requiredStrings(m, "context") {
			return nil, domain.ErrProtocol
		}
		out["message"] = domain.Object{"context": m["context"], "retriever_resources": m["retriever_resources"]}
	default:
		if !requiredStrings(m, "text") {
			return nil, domain.ErrProtocol
		}
		out["message"] = domain.Object{"text": m["text"]}
	}
	return out, nil
}
