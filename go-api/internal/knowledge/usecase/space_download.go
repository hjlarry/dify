package usecase

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type SpaceDownload struct {
	Filename, ContentType, Checksum string
	Size                            int64
	key, tenant                     string
}

// Resolve through the authorized revision, never through an object key
// from the caller. Each read is authorized against the same remote space.
func (s *Service) spaceDownload(ctx context.Context, t ProductTarget, id string) (SpaceDownload, error) {
	var file SpaceDownload
	g, err := s.productGrant(ctx, t, "getLogicalDocument", id)
	if err != nil {
		return file, err
	}
	t.remote = g.Space
	doc, err := s.readProduct(ctx, g, domain.ProductCall{}, "LogicalDocumentResponse")
	if err != nil {
		return file, err
	}
	if doc["id"] != id {
		return file, domain.ErrRetrieval
	}
	revision, _ := doc["active"].(domain.Object)
	if revision == nil {
		if doc["status"] != "failed" {
			return file, domain.SpaceRejection(404)
		}
		page, err := s.ReadProduct(ctx, t, "listDocumentRevisions", id, domain.ProductCall{Query: map[string]string{"limit": "1"}}, "DocumentRevisionListResponse")
		if err != nil {
			return file, err
		}
		if items := productItems(page); len(items) > 0 {
			revision, _ = items[0].(domain.Object)
		}
		if revision["state"] != "failed" {
			return file, domain.SpaceRejection(404)
		}
	}
	if revision["document_id"] != id || revision["knowledge_space_id"] != g.Space {
		return file, domain.ErrRetrieval
	}
	assetID := productText(revision, "document_asset_id")
	asset, err := s.ReadProduct(ctx, t, "getDocument", assetID, domain.ProductCall{}, "DocumentResponse")
	if err != nil {
		return file, err
	}
	if asset["id"] != assetID {
		return file, domain.ErrRetrieval
	}
	version, vok := domain.SpaceRevisionValue(asset["version"])
	expected, eok := domain.SpaceRevisionValue(revision["document_asset_version"])
	if !vok || !eok || version != expected {
		return file, domain.SpaceRejection(404)
	}
	file = SpaceDownload{Filename: productText(asset, "filename"), ContentType: productText(asset, "mime_type"), Checksum: productText(asset, "sha256"), key: productText(asset, "object_key"), tenant: g.Tenant}
	size, ok := domain.SpaceRevisionValue(asset["size_bytes"])
	hash, err := hex.DecodeString(file.Checksum)
	if !ok || err != nil || len(hash) != sha256.Size || strings.ContainsAny(file.ContentType, "\r\n") {
		return SpaceDownload{}, domain.ErrRetrieval
	}
	file.Size = size
	if !spaceObjectBound(file.key, g.Tenant, g.Space) {
		return SpaceDownload{}, domain.ErrDocumentObjectMissing
	}
	return file, nil
}

func spaceObjectBound(key, tenant, space string) bool {
	normalized, err := domain.SpaceObjectKey(key)
	prefix := tenant + "/spaces/" + space + "/"
	return err == nil && key == normalized && (strings.HasPrefix(key, prefix) || strings.HasPrefix(key, "namespaces/"+prefix))
}

func (f Files) openDocument(ctx context.Context, file SpaceDownload) (io.ReadCloser, error) {
	obj, body, err := f.StreamSpaceObject(ctx, file.key)
	if err != nil {
		if errors.Is(err, domain.ErrSpaceStorage) {
			return nil, domain.ErrDocumentObjectStorage
		}
		return nil, domain.ErrDocumentObjectMissing
	}
	checksum, _ := hex.DecodeString(file.Checksum)
	if obj.Size != file.Size || obj.Source != "" && obj.Metadata["tenant_id"] != file.tenant || obj.Checksum != base64.StdEncoding.EncodeToString(checksum) {
		_ = body.Close()
		return nil, domain.ErrDocumentObjectMissing
	}
	return body, nil
}

func (s *Service) OpenSpaceDocument(ctx context.Context, t ProductTarget, id string) (SpaceDownload, io.ReadCloser, error) {
	file, err := s.spaceDownload(ctx, t, id)
	if err != nil {
		return file, nil, err
	}
	body, err := s.Files.openDocument(ctx, file)
	return file, body, err
}

func (s *Service) ArchiveSpaceDocuments(ctx context.Context, t ProductTarget, raw domain.Object, out io.Writer) error {
	data, err := productPayload("DocumentBatchDownloadPayload", raw)
	if err != nil {
		return err
	}
	ids := data["document_ids"].([]any)
	files := make([]SpaceDownload, 0, len(ids))
	for _, v := range ids {
		file, err := s.spaceDownload(ctx, t, v.(string))
		if err != nil {
			return err
		}
		files = append(files, file)
	}
	remaining := int64(500 << 20)
	for _, file := range files {
		if file.Size > remaining {
			return domain.ErrDocumentArchiveSize
		}
		remaining -= file.Size
	}
	z := zip.NewWriter(out)
	seen := map[string]bool{}
	for _, file := range files {
		body, err := s.Files.openDocument(ctx, file)
		if err != nil {
			return err
		}
		name := file.Filename
		if strings.HasSuffix(name, "/") {
			name = "file"
		}
		entry, err := z.Create(archiveName(name, seen))
		if err == nil {
			_, err = io.CopyN(entry, body, file.Size)
		}
		if closeErr := body.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return domain.ErrDocumentObjectStorage
		}
	}
	if err := z.Close(); err != nil {
		return domain.ErrDocumentObjectStorage
	}
	return nil
}
