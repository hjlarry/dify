package domain

import (
	"crypto/sha256"
	"fmt"
	"math"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Source imports identify their logical documents by provider item within
// the new source. The old document UUID has no meaning to KnowledgeFS.
func UpgradeProviderItem(kind string, info Object) string {
	switch kind {
	case "website_crawl":
		return fmt.Sprintf("%x", sha256.Sum256([]byte(Text(info["url"]))))
	case "notion_import":
		v, _ := pyjson.CompactASCII([]any{notionWorkspace(info), Text(info["notion_page_id"])})
		return v
	}
	return ""
}

func UpgradeMetadata(config, data Object) (Object, error) {
	patch := Object{}
	fields, _ := config["metadata_fields"].([]any)
	for _, item := range fields {
		field, _ := item.(Object)
		name := Text(field["name"])
		value, present := data[name]
		if !present || systemField(name) {
			continue
		}
		if field["type"] == "time" && value != nil {
			iso, ok := upgradeTimestamp(value)
			if !ok {
				return nil, errtext.Errorf("Metadata field %s has an invalid time value", pyjson.Repr(name))
			}
			value = iso
		}
		patch[name] = value
	}
	return patch, nil
}

func systemField(name string) bool {
	for _, field := range BuiltinMetadata() {
		if field["name"] == name {
			return true
		}
	}
	return false
}

func upgradeTimestamp(v any) (string, bool) {
	switch v.(type) {
	case string, bool:
		return "", false
	}
	seconds, ok := upgradeNumber(v, false)
	if !ok || seconds < -62135596801 || seconds >= 253402300800 {
		return "", false
	}
	whole, fraction := math.Modf(seconds)
	// Python datetime.fromtimestamp rounds the fractional second to
	// microseconds before normalizing a carry across the second boundary.
	stamp := time.Unix(int64(whole), int64(math.RoundToEven(fraction*1e6))*1000).UTC()
	if stamp.Year() < 1 || stamp.Year() > 9999 {
		return "", false
	}
	if stamp.Nanosecond() == 0 {
		return stamp.Format("2006-01-02T15:04:05Z"), true
	}
	return stamp.Format("2006-01-02T15:04:05.000000Z"), true
}
