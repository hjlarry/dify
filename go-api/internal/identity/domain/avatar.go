package domain

import "strings"

var (
	ErrAvatar         = Reject(400, "invalid_param", "Avatar file is invalid.")
	ErrAvatarNotFound = Reject(404, "not_found", "Avatar file not found")
)

func ExternalAvatar(value string) bool {
	return strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")
}

// Older crops were stored with PNG media and the source extension.
func RasterAvatar(ext, media string, allowLegacy bool) bool {
	switch ext {
	case "png":
		return media == "image/png"
	case "jpg", "jpeg":
		return media == "image/jpeg"
	case "webp", "gif":
		return media == "image/"+ext || allowLegacy && media == "image/png"
	case "bmp":
		return media == "image/bmp"
	default:
		return false
	}
}
