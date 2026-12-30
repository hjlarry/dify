package domain

import (
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"strings"
)

const QueryImageLimit = 10 << 20
const QueryImagesTotal = 32 << 20

var ErrQueryImageMissing = identity.Reject(404, "query_image_not_found", "Query image was not found")

func (u Upload) QueryImageMetadata() (QueryImage, error) {
	media, _, _ := strings.Cut(u.Media, ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return QueryImage{}, identity.Reject(400, "query_image_mime_unsupported", "Query image MIME type is not supported")
	}
	if u.Size < 1 {
		return QueryImage{}, identity.Reject(400, "query_image_empty", "Query image is empty")
	}
	if u.Size > QueryImageLimit {
		return QueryImage{}, identity.Reject(413, "query_image_too_large", "Query image exceeds max bytes 10485760")
	}
	return QueryImage{Upload: u.ID, Size: u.Size, Media: media}, nil
}
