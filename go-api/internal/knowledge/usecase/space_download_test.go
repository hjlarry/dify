package usecase

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestSpaceDownloadIdentity(t *testing.T) {
	s, target, remote := productService(t)
	doc, asset := uuid.NewString(), uuid.NewString()
	digest := strings.Repeat("f", 64)
	for _, failure := range []string{"getLogicalDocument", "getDocument", "listDocumentRevisions", "logical", "revision", "asset", "hash", "media", "changed space"} {
		t.Run(failure, func(t *testing.T) {
			s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
				if failure == g.Operation {
					return nil, domain.SpaceRejection(503)
				}
				switch g.Operation {
				case "getLogicalDocument":
					rev := domain.Object{"contentHash": digest, "createdAt": initialAt, "documentAssetId": asset, "documentAssetVersion": 1, "documentId": doc, "knowledgeSpaceId": remote, "mimeType": "text/plain", "revision": 1, "sizeBytes": 4, "state": "active"}
					row := domain.Object{"createdAt": initialAt, "updatedAt": initialAt, "id": doc, "knowledgeSpaceId": remote, "active": rev, "activeRevision": 1, "rowVersion": 1, "status": "ready", "title": "doc", "userMetadata": domain.Object{}}
					switch failure {
					case "logical":
						row["id"] = uuid.NewString()
					case "revision":
						rev["documentId"] = uuid.NewString()
					case "listDocumentRevisions":
						row["active"], row["activeRevision"], row["status"] = nil, nil, "failed"
					}
					return row, nil
				case "getDocument":
					row := domain.Object{"createdAt": initialAt, "filename": "asset.txt", "id": asset, "knowledgeSpaceId": remote, "metadata": domain.Object{}, "mimeType": "text/plain", "objectKey": target.Tenant + "/spaces/" + remote + "/body", "parserStatus": "parsed", "sha256": digest, "version": 1, "sizeBytes": 4}
					switch failure {
					case "asset":
						row["id"] = uuid.NewString()
					case "hash":
						row["sha256"] = "invalid"
					case "media":
						row["mimeType"] = "text/plain\r\nnext"
					case "changed space":
						row["knowledgeSpaceId"] = uuid.NewString()
					}
					return row, nil
				}
				t.Fatal(g.Operation)
				return nil, domain.ErrRetrieval
			}
			_, err := s.spaceDownload(t.Context(), target, doc)
			want := error(domain.ErrRetrieval)
			switch failure {
			case "getLogicalDocument", "getDocument", "listDocumentRevisions":
				want = domain.SpaceRejection(503)
			}
			if !errors.Is(err, want) {
				t.Fatal(err)
			}
		})
	}
}

type unavailableMedia struct {
	blob.Store
	cause error
}

func (m unavailableMedia) Stream(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, m.cause
}

func TestSpaceMediaFailures(t *testing.T) {
	ctx := t.Context()
	s, p, remote := productService(t)
	doc := uuid.NewString()
	key := p.Tenant + "/spaces/" + remote + "/documents/" + doc + "/assets/original"
	store := blob.Local{Root: t.TempDir()}
	s.Files.Objects = store
	ref := domain.Object{"objectKey": key}
	entry := domain.Object{"id": "picture", "modality": "image", "assetRef": ref, "parseElementId": "item", "sectionPath": []any{}}
	manifest := domain.Object{"id": "manifest", "knowledgeSpaceId": remote, "documentAssetId": doc, "createdAt": initialAt, "artifactHash": "hash", "manifestVersion": "v1", "version": 1, "items": []any{entry}}
	var value any = manifest
	s.ProductJSON = func(context.Context, domain.SpaceGrant, domain.ProductCall) (any, error) { return value, nil }
	reject := func(want error) {
		t.Helper()
		_, stream, err := s.OpenSpaceMedia(ctx, p, doc, "picture", "")
		if stream != nil || !errors.Is(err, want) {
			t.Fatal(stream, err)
		}
	}
	value = []any{}
	reject(domain.ErrRetrieval)
	value = manifest
	manifest["documentAssetId"] = uuid.NewString()
	reject(domain.ErrMultimodalMissing)
	manifest["documentAssetId"] = doc
	reject(domain.ErrMultimodalMissing)
	media := "image/png"
	obj, err := s.Files.PutSpaceObject(ctx, key, []byte("body"), map[string]string{}, &media, nil)
	if err != nil {
		t.Fatal(err)
	}
	file, stream, err := s.OpenSpaceMedia(ctx, p, doc, "picture", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	if file.Checksum != obj.Checksum || file.ContentType != media || file.Size != 4 {
		t.Fatal(file)
	}
	s.Files.Objects = unavailableMedia{store, fs.ErrNotExist}
	reject(domain.ErrMultimodalMissing)
	s.Files.Objects = unavailableMedia{store, fs.ErrPermission}
	reject(domain.ErrDocumentObjectStorage)
	s.Files.Objects = store
	if err := store.Remove(ctx, domain.SpaceSidecarPath(key)); err != nil {
		t.Fatal(err)
	}
	reject(domain.ErrDocumentObjectStorage)
}
