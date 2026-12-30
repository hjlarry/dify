package usecase

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) documentManifest(ctx context.Context, t ProductTarget, doc string) (domain.Object, error) {
	g, err := s.productGrant(ctx, t, "getDocumentMultimodalManifest", doc)
	if err != nil {
		return nil, err
	}
	value, err := s.ProductJSON(ctx, g, domain.ProductCall{})
	if err != nil {
		return nil, err
	}
	row, ok := value.(domain.Object)
	if !ok {
		return nil, domain.ErrRetrieval
	}
	manifest, err := productResponse("_MultimodalManifestReply", row)
	if err != nil {
		return nil, err
	}
	if manifest["document_asset_id"] != doc || manifest["knowledge_space_id"] != g.Space {
		return nil, domain.ErrManifestMissing
	}
	return manifest, nil
}

func storedMedia(item domain.Object, variant string) domain.Object {
	ref, _ := item["asset_ref"].(domain.Object)
	if variant != "" {
		variants, _ := ref["variants"].(domain.Object)
		ref, _ = variants[variant].(domain.Object)
	}
	if productText(ref, "object_key") == "" {
		return nil
	}
	return ref
}

func (s *Service) SpaceManifest(ctx context.Context, t ProductTarget, doc string, link func(string, string) string) (domain.Object, error) {
	manifest, err := s.documentManifest(ctx, t, doc)
	if err != nil {
		return nil, err
	}
	for _, v := range manifest["items"].([]any) {
		item := v.(domain.Object)
		if storedMedia(item, "") != nil {
			item["asset_url"] = link(productText(item, "id"), "")
		}
		if storedMedia(item, "thumbnail") != nil {
			item["thumbnail_url"] = link(productText(item, "id"), "thumbnail")
		}
	}
	// The public schema drops storage paths, digests and all private variants.
	return productResponse("KnowledgeFSDocumentMultimodalManifestResponse", manifest)
}

func (s *Service) OpenSpaceMedia(ctx context.Context, t ProductTarget, doc, id, variant string) (SpaceDownload, io.ReadCloser, error) {
	var file SpaceDownload
	manifest, err := s.documentManifest(ctx, t, doc)
	if errors.Is(err, domain.ErrManifestMissing) {
		return file, nil, domain.ErrMultimodalMissing
	}
	if err != nil {
		return file, nil, err
	}
	var ref domain.Object
	for _, v := range manifest["items"].([]any) {
		item := v.(domain.Object)
		if item["id"] == id {
			ref = storedMedia(item, variant)
			break
		}
	}
	key := productText(ref, "object_key")
	space := productText(manifest, "knowledge_space_id")
	prefix := t.Tenant + "/spaces/" + space + "/documents/" + doc + "/assets/"
	if !strings.HasPrefix(key, prefix) || !spaceObjectBound(key, t.Tenant, space) {
		return file, nil, domain.ErrMultimodalMissing
	}
	obj, err := s.Files.SpaceObject(ctx, key)
	if errors.Is(err, domain.ErrSpaceObjectMissing) {
		return file, nil, domain.ErrMultimodalMissing
	}
	if err != nil {
		return file, nil, domain.ErrDocumentObjectStorage
	}
	if obj.Size > 25<<20 {
		return file, nil, domain.ErrMultimodalSize
	}
	if obj.Source != "" && obj.Metadata["tenant_id"] != t.Tenant {
		return file, nil, domain.ErrMultimodalMissing
	}
	file = SpaceDownload{Size: obj.Size, ContentType: productText(ref, "content_type"), Checksum: productText(ref, "sha256")}
	if file.ContentType == "" && obj.ContentType != nil {
		file.ContentType = *obj.ContentType
	}
	file.ContentType = strings.ToLower(strings.TrimSpace(file.ContentType))
	if file.Checksum == "" {
		file.Checksum = obj.Checksum
	}
	_, body, err := s.Files.streamSpaceRecord(ctx, obj)
	if errors.Is(err, domain.ErrSpaceCorrupt) {
		return file, nil, domain.ErrMultimodalMissing
	}
	if err != nil {
		return file, nil, domain.ErrDocumentObjectStorage
	}
	return file, body, nil
}
