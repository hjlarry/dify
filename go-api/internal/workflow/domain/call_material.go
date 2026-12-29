package domain

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
)

const (
	ErrMaterialReference CallError = "invalid_material_reference"
	ErrMaterialScope     CallError = "material_scope_unavailable"
	ErrMaterialMissing   CallError = "material_not_available"
	ErrMaterialMetadata  CallError = "material_metadata_unavailable"
	ErrMaterialType      CallError = "material_type_not_supported"
	ErrMaterialMedia     CallError = "material_media_not_supported"
	ErrMaterialSize      CallError = "material_size_exceeded"
	ErrMaterialCheck     CallError = "material_check_unavailable"
)

// MaterialID decodes both legacy IDs and file references. Only a record ID
// may cross this boundary. No caller-selected storage location is valid.
func MaterialID(reference string) (string, error) {
	if encoded, ok := strings.CutPrefix(reference, "dify-file-ref:"); ok {
		raw, err := base64.URLEncoding.DecodeString(encoded)
		var payload struct {
			ID  string  `json:"record_id"`
			Key *string `json:"storage_key"`
		}
		if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Key != nil {
			return "", ErrMaterialReference
		}
		reference = payload.ID
	}
	id, err := uuid.Parse(reference)
	if err != nil {
		return "", ErrMaterialReference
	}
	return id.String(), nil
}

// MaterialKind follows Graphon's MIME classification even for files with
// generic or misleading extensions.
func MaterialKind(media string) string {
	name, _, _ := strings.Cut(media, ";")
	name = strings.ToLower(strings.TrimSpace(name))
	typ, _, _ := strings.Cut(name, "/")
	switch typ {
	case "image", "audio", "video":
		return typ
	case "text":
		return "document"
	}
	switch name {
	case "application/epub+zip", "application/msword", "application/pdf", "application/dps", "application/et", "application/kswps",
		"application/vnd.ms-excel", "application/vnd.ms-outlook", "application/vnd.ms-powerpoint", "application/vnd.oasis.opendocument.text", "message/rfc822":
		return "document"
	}
	if strings.HasPrefix(name, "application/vnd.openxmlformats-officedocument") || strings.HasPrefix(name, "application/wps-office") {
		return "document"
	}
	return "custom"
}
