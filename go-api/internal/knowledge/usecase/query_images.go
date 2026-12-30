package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var (
	imageMissing = domain.ErrQueryImageMissing
	invalidGrant = identity.Reject(400, "query_image_grant_invalid", "Workflow query image grant is invalid")
)

// The grant keys are ordered to match Dify's compact sorted JSON. The
// backing kind is authoritative even if two tables share the same UUID.
type imageGrant struct {
	Expires int64  `json:"exp"`
	ID      string `json:"fileId"`
	Kind    string `json:"fileKind"`
	Subject string `json:"subjectId"`
	Tenant  string `json:"tenantId"`
	Version int    `json:"v"`
}

func (f Files) imageSignature(encoded string) string {
	mac := hmac.New(sha256.New, []byte(f.Preview.Secret))
	mac.Write([]byte("knowledge-fs-workflow-query-image-v1." + encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (f Files) verifyImageGrant(value, tenant, subject, id string, now time.Time) (bool, error) {
	if f.Preview.Secret == "" || len(value) > 2048 || subject == "" {
		return false, invalidGrant
	}
	payload, sig, ok := strings.Cut(value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(f.imageSignature(payload))) {
		return false, invalidGrant
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var g imageGrant
	if err != nil || json.Unmarshal(raw, &g) != nil || g.Version != 1 || g.ID != id || g.Tenant != tenant || g.Subject != subject || g.Kind != "tool_file" && g.Kind != "upload_file" {
		return false, invalidGrant
	}
	if g.Expires <= now.Unix() {
		return false, identity.Reject(400, "query_image_grant_expired", "Workflow query image grant has expired")
	}
	return g.Kind == "tool_file", nil
}

func queryMetadata(u domain.Upload) (domain.QueryImage, error) {
	if u.AgentRun != "" || uuid.Validate(u.ID) != nil {
		return domain.QueryImage{}, imageMissing
	}
	return u.QueryImageMetadata()
}

// GrantQueryImage accepts only records already resolved in the actor's
// file access scope. Never sign the file metadata supplied by a graph.
func (f Files) GrantQueryImage(c domain.Caller, u domain.Upload, tool bool, now time.Time) (domain.QueryImage, error) {
	if !c.Valid() || c.Tenant != u.Tenant || uuid.Validate(c.Tenant) != nil || uuid.Validate(c.App) != nil || f.Preview.Secret == "" {
		return domain.QueryImage{}, invalidGrant
	}
	image, err := queryMetadata(u)
	if err != nil {
		return domain.QueryImage{}, err
	}
	g := imageGrant{Expires: now.Unix() + 300, ID: u.ID, Kind: "upload_file", Subject: "dify-app:" + c.App, Tenant: c.Tenant, Version: 1}
	if tool {
		g.Kind = "tool_file"
	}
	b, err := json.Marshal(g)
	if err != nil {
		return domain.QueryImage{}, invalidGrant
	}
	payload := base64.RawURLEncoding.EncodeToString(b)
	image.Grant = payload + "." + f.imageSignature(payload)
	return image, nil
}

func (f Files) AgentQueryImage(ctx context.Context, p domain.SpacePrincipal, id string) (domain.QueryImage, error) {
	if !p.Valid() || uuid.Validate(id) != nil {
		return domain.QueryImage{}, imageMissing
	}
	u, err := f.Store.Upload(ctx, p.Tenant, id)
	if err != nil || u.ID != id || u.Tenant != p.Tenant {
		return domain.QueryImage{}, imageMissing
	}
	if p.Channel == "interactive" {
		if u.Actor != p.User || u.Role != "account" {
			return domain.QueryImage{}, imageMissing
		}
		return queryMetadata(u)
	}
	if p.Role == "end-user" && (u.Actor != p.User || strings.ReplaceAll(u.Role, "_", "-") != "end-user") {
		return domain.QueryImage{}, imageMissing
	}
	return f.GrantQueryImage(p.Caller, u, false, time.Now())
}

func (s *Service) LoadQueryImage(ctx context.Context, tenant, subject, id string, grant *string) (domain.QueryImage, []byte, error) {
	var empty domain.QueryImage
	if uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return empty, nil, imageMissing
	}
	tool := false
	var err error
	if grant != nil {
		tool, err = s.Files.verifyImageGrant(*grant, tenant, subject, id, time.Now())
		if err != nil {
			return empty, nil, err
		}
	}
	var u domain.Upload
	if tool {
		u, err = s.Files.Store.ToolFile(ctx, tenant, id)
	} else {
		u, err = s.Files.Store.Upload(ctx, tenant, id)
	}
	if err != nil || u.Tenant != tenant || u.ID != id {
		return empty, nil, imageMissing
	}
	if grant == nil {
		actor := strings.TrimSpace(strings.TrimPrefix(subject, "dify-account:"))
		role := "account"
		if token, ok := strings.CutPrefix(actor, "dify-dataset-api-key:"); ok {
			if uuid.Validate(token) != nil {
				return empty, nil, imageMissing
			}
			active, err := s.Store.ActiveSpaceImageKey(ctx, tenant, token)
			if err != nil || !active {
				return empty, nil, imageMissing
			}
			actor, role = token, "dataset_api_key"
		}
		if actor == "" || actor != u.Actor || u.Role != role {
			return empty, nil, imageMissing
		}
	}
	image, err := queryMetadata(u)
	if err != nil {
		return empty, nil, err
	}
	var data []byte
	if tool {
		data, err = s.Files.ToolBytes(ctx, u)
	} else {
		data, err = s.Files.Bytes(ctx, u)
	}
	if err != nil || int64(len(data)) != u.Size {
		return empty, nil, identity.Reject(400, "query_image_size_invalid", "Query image size does not match its metadata")
	}
	detected := domain.DetectQueryImage(data)
	if detected == "" {
		return empty, nil, identity.Reject(400, "query_image_content_unsupported", "Query image content is not supported")
	}
	if detected != image.Media {
		return empty, nil, identity.Reject(400, "query_image_mime_mismatch", "Query image content does not match its MIME type")
	}
	return image, data, nil
}

func rejectedImage(err error) error {
	var reason *identity.Rejection
	if errors.As(err, &reason) {
		status := 422
		if reason.Status == 413 {
			status = 413
		}
		return domain.ProductViolation(status, "queryImages", strings.ToUpper(reason.Code))
	}
	return err
}

func (s *Service) UploadQueryImage(ctx context.Context, t ProductTarget, input domain.FileInput) (domain.Object, error) {
	if t.Channel != "service" || t.Role != "dataset" || t.remote == "" {
		return nil, domain.ErrProductAccess
	}
	if input.Name == "" {
		input.Name = "query-image"
	}
	if !utf8.ValidString(input.Name) || utf8.RuneCountInString(input.Name) > 200 || strings.ContainsAny(input.Name, "/\\\x00") {
		return nil, domain.ProductViolation(422, "file", "invalid_filename")
	}
	// Validate against the same MIME and byte limits as the engine's image reader.
	u := domain.Upload{Name: input.Name, Media: input.Media, Size: int64(len(input.Data))}
	image, err := u.QueryImageMetadata()
	if err != nil {
		return nil, rejectedImage(err)
	}
	detected := domain.DetectQueryImage(input.Data)
	if detected == "" {
		return nil, domain.ProductViolation(422, "queryImages", "QUERY_IMAGE_CONTENT_UNSUPPORTED")
	}
	if detected != image.Media {
		return nil, domain.ProductViolation(422, "queryImages", "QUERY_IMAGE_MIME_MISMATCH")
	}
	u.Media = image.Media
	u.Extension = strings.TrimPrefix(u.Media, "image/")
	if u.Extension == "jpeg" {
		u.Extension = "jpg"
	}
	saved, err := s.Files.persist(ctx, t.Tenant, "", t.User, "dataset_api_key", u, input)
	if errors.Is(err, domain.ErrForbidden) {
		return nil, rejectedImage(imageMissing)
	}
	if err != nil {
		return nil, err
	}
	return domain.Object{"upload_file_id": saved.ID, "byte_size": saved.Size, "mime_type": saved.Media}, nil
}

func (s *Service) checkQueryImages(ctx context.Context, t ProductTarget, body domain.Object, mark bool) error {
	images, _ := body["queryImages"].([]any)
	if len(images) == 0 {
		return nil
	}
	ids := make([]string, len(images))
	for i, item := range images {
		image, _ := item.(domain.Object)
		ids[i] = productText(image, "uploadFileId")
	}
	err := s.Store.CheckQueryImages(ctx, t.Caller, t.Control, ids, mark)
	if err == nil {
		return nil
	}
	if t.Channel == "service" {
		return rejectedImage(err)
	}
	var reason *identity.Rejection
	if !errors.As(err, &reason) {
		return err
	}
	switch reason.Status {
	case 404:
		return identity.Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
	case 413:
		return identity.Reject(413, "request_entity_too_large", "The data value transmitted exceeds the capacity limit.")
	default:
		return domain.ErrProductRequest
	}
}
