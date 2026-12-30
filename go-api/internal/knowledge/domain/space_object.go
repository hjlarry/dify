package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

const (
	MaxSpaceObject  = 64 << 20
	SpaceObjectRoot = "knowledge-fs/objects/"
)

var (
	ErrManifestMissing       = identity.Reject(404, "not_found", "Agent Knowledge Base document multimodal manifest not found")
	ErrMultimodalMissing     = identity.Reject(404, "not_found", "Agent Knowledge Base document multimodal asset not found")
	ErrMultimodalSize        = identity.Reject(413, "request_entity_too_large", "Agent Knowledge Base document multimodal asset is too large")
	ErrDocumentObjectMissing = identity.Reject(404, "not_found", "Agent Knowledge Base document object not found")
	ErrDocumentObjectStorage = identity.Reject(503, "service_unavailable", "Agent Knowledge Base object storage is unavailable")
	ErrDocumentArchiveSize   = identity.Reject(413, "request_entity_too_large", "Agent Knowledge Base batch download exceeds the size limit")
	ErrSpaceObjectRequest    = identity.Reject(400, "knowledge_fs_object_storage_invalid_request", "KnowledgeFS object storage request is invalid.")
	ErrSpaceObjectMissing    = identity.Reject(404, "knowledge_fs_object_not_found", "KnowledgeFS object was not found.")
	ErrSpaceObjectSize       = identity.Reject(413, "knowledge_fs_object_too_large", "KnowledgeFS object exceeds the configured size limit.")
	ErrSpaceChecksum         = identity.Reject(422, "knowledge_fs_object_checksum_mismatch", "KnowledgeFS object checksum does not match the request body.")
	ErrSpaceCorrupt          = identity.Reject(502, "knowledge_fs_object_corrupt", "KnowledgeFS object metadata is inconsistent.")
	ErrSpaceStorage          = identity.Reject(503, "knowledge_fs_object_storage_unavailable", "Dify object storage is unavailable for KnowledgeFS.")
)

type SpaceObject struct {
	Key         string            `json:"key"`
	Checksum    string            `json:"checksumSha256Base64"`
	ContentType *string           `json:"contentType"`
	Metadata    map[string]string `json:"metadata"`
	Size        int64             `json:"sizeBytes"`
	// Only the local upload flow can set Source. It never comes from callback metadata.
	Source string `json:"-"`
}

func SpaceObjectKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "." || !fs.ValidPath(key) || len(key) > 1024 || strings.ContainsAny(key, "\\\x00") {
		return "", ErrSpaceObjectRequest
	}
	return key, nil
}

func SpaceSidecarPath(key string) string {
	digest := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(digest[:])
	return "knowledge-fs/object-metadata/" + h[:2] + "/" + h[2:4] + "/" + h + ".json"
}

func SpaceMetadata(data []byte) (map[string]string, error) {
	var fields map[string]any
	if !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || fields == nil || len(fields) > 64 {
		return nil, ErrSpaceObjectRequest
	}
	values := make(map[string]string, len(fields))
	for k, v := range fields {
		s, ok := v.(string)
		if !ok {
			return nil, ErrSpaceObjectRequest
		}
		values[k] = s
	}
	return values, nil
}

func validSpaceChecksum(value string) bool {
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) == sha256.Size && base64.StdEncoding.EncodeToString(raw) == value
}

func (obj *SpaceObject) normalize() error {
	key, err := SpaceObjectKey(obj.Key)
	if err != nil || obj.Size < 0 || obj.Metadata == nil || len(obj.Metadata) > 64 {
		return ErrSpaceObjectRequest
	}
	obj.Key = key
	for k, v := range obj.Metadata {
		if k == "" || len(k) > 64 || len(v) > 1024 {
			return ErrSpaceObjectRequest
		}
	}
	if obj.ContentType != nil {
		v := strings.TrimSpace(*obj.ContentType)
		if v == "" || utf8.RuneCountInString(v) > 255 || strings.ContainsAny(v, "\r\n\x00") {
			return ErrSpaceObjectRequest
		}
		obj.ContentType = &v
	}
	if obj.Size > MaxSpaceObject {
		return ErrSpaceObjectSize
	}
	if !validSpaceChecksum(obj.Checksum) {
		return ErrSpaceObjectRequest
	}
	if obj.Source != "" {
		obj.Source = strings.TrimSpace(obj.Source)
		tenant := strings.TrimSpace(obj.Metadata["tenant_id"])
		name, ok := strings.CutPrefix(obj.Source, "upload_files/"+tenant+"/")
		if !ok || tenant == "" || strings.Contains(tenant, "/") || !fs.ValidPath(obj.Source) || strings.Contains(obj.Source, "\\") || strings.Contains(name, "/") || strings.ContainsRune(obj.Source, 0) || obj.Size == 0 {
			return ErrSpaceObjectRequest
		}
		if strings.HasPrefix(key, "namespaces/") && !strings.HasPrefix(key, "namespaces/"+tenant+"/") {
			return ErrSpaceObjectRequest
		}
	}
	return nil
}

func NewSpaceObject(key string, body []byte, metadata map[string]string, contentType, checksum *string) (SpaceObject, error) {
	if len(body) > MaxSpaceObject {
		return SpaceObject{}, ErrSpaceObjectSize
	}
	digest := sha256.Sum256(body)
	obj := SpaceObject{Key: key, Checksum: base64.StdEncoding.EncodeToString(digest[:]), Size: int64(len(body)), ContentType: contentType, Metadata: metadata}
	if err := obj.normalize(); err != nil {
		return SpaceObject{}, err
	}
	if checksum != nil {
		if !validSpaceChecksum(*checksum) {
			return SpaceObject{}, ErrSpaceObjectRequest
		}
		if *checksum != obj.Checksum {
			return SpaceObject{}, ErrSpaceChecksum
		}
	}
	return obj, nil
}

// Sidecar retains the release's sorted, ASCII-escaped JSON for in-place upgrades.
func (obj SpaceObject) Sidecar() ([]byte, error) {
	if err := obj.normalize(); err != nil {
		return nil, err
	}
	data := Object{"version": 1, "key": obj.Key, "metadata": obj.Metadata, "size_bytes": obj.Size,
		"checksum_sha256_base64": obj.Checksum, "content_type": obj.ContentType}
	if obj.Source != "" {
		data["version"] = 2
		data["source_path"] = obj.Source
	}
	raw, err := pyjson.CompactASCII(data)
	return []byte(raw), err
}

func ReadSpaceSidecar(key string, data []byte) (SpaceObject, error) {
	var raw struct {
		Key      string
		Checksum string          `json:"checksum_sha256_base64"`
		Size     *int64          `json:"size_bytes"`
		Content  json.RawMessage `json:"content_type"`
		Metadata json.RawMessage
		Source   *string `json:"source_path"`
		Version  int
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &raw) != nil || raw.Size == nil {
		return SpaceObject{}, ErrSpaceCorrupt
	}
	obj := SpaceObject{Key: raw.Key, Checksum: raw.Checksum, Size: *raw.Size}
	switch raw.Version {
	case 1:
		if raw.Source != nil {
			return SpaceObject{}, ErrSpaceCorrupt
		}
	case 2:
		if raw.Source == nil || *raw.Source == "" {
			return SpaceObject{}, ErrSpaceCorrupt
		}
		obj.Source = *raw.Source
	default:
		return SpaceObject{}, ErrSpaceCorrupt
	}
	metadata, err := SpaceMetadata(raw.Metadata)
	obj.Metadata = metadata
	if err != nil || json.Unmarshal(raw.Content, &obj.ContentType) != nil || obj.normalize() != nil || obj.Key != key {
		return SpaceObject{}, ErrSpaceCorrupt
	}
	return obj, nil
}
