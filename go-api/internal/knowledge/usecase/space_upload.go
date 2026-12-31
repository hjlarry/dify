package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"golang.org/x/sync/semaphore"
)

// Reserve before reading. A single file with a larger plan limit may run
// by itself. Canceled callers release any partially acquired reservation.
const spaceBufferBytes = 30 << 20

type uploadBudget struct {
	slots, capacity *semaphore.Weighted
}

func newUploadBudget() uploadBudget {
	return uploadBudget{semaphore.NewWeighted(2), semaphore.NewWeighted(spaceBufferBytes)}
}

var bufferedUploads = newUploadBudget()

func (b uploadBudget) reserve(ctx context.Context, limit int64) (func(), error) {
	if limit <= 0 {
		return nil, domain.ErrProductRequest
	}
	if err := b.slots.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	size := min(int64(spaceBufferBytes), limit)
	if err := b.capacity.Acquire(ctx, size); err != nil {
		b.slots.Release(1)
		return nil, err
	}
	return func() { b.capacity.Release(size); b.slots.Release(1) }, nil
}

type ReadSpaceUpload func(int64) (domain.SpaceUpload, error)

func (s *Service) UploadSpaceFile(ctx context.Context, t ProductTarget, session string, read ReadSpaceUpload) (domain.Object, error) {
	operation, reply := "uploadSmallFile", "SmallFileUploadResponse"
	if session == "" {
		operation, reply = "createDocument", "DocumentUploadAcceptedResponse"
	}
	grant, err := s.productGrant(ctx, t, operation, session)
	if err != nil {
		return nil, err
	}
	op, _ := domain.ProductSpec(operation)
	release, err := bufferedUploads.reserve(ctx, op.MaxRequest)
	if err != nil {
		return nil, err
	}
	defer release()
	t.renewTrace, t.remote = grant.Trace, grant.Space
	refresh := func() error {
		if time.Until(grant.ExpiresAt) > 15*time.Second {
			return nil
		}
		var err error
		grant, err = s.productGrant(ctx, t, operation, session)
		return err
	}
	if err := refresh(); err != nil {
		return nil, err
	}
	file, err := read(op.MaxRequest)
	if err != nil {
		return nil, err
	}
	if len(file.Body) == 0 {
		return nil, domain.ErrProductRejected
	}
	if int64(len(file.Body)) > op.MaxRequest {
		return nil, domain.SpaceRejection(413)
	}
	if err := refresh(); err != nil {
		return nil, err
	}
	result, err := s.readProduct(ctx, grant, domain.ProductCall{Upload: &file}, reply)
	if err != nil && session != "" && s.canCompleteSmallUpload(ctx, grant, file, err) {
		// In the pinned engine the binary handler attempts publication with
		// upload_sessions.write. Re-authorize completion separately, preserving
		// the engine's checks on the session, expiry, integrity and quota.
		t.renewTrace = ""
		cmd := ProductWrite{Operation: "completeUploadSession", Input: "UploadSessionCompletePayload", Reply: "UploadSessionMutationResponse"}
		return s.WriteProduct(ctx, t, cmd, session, domain.Object{}, domain.ProductCall{})
	}
	if err != nil {
		return nil, err
	}
	if session != "" {
		row, _ := result["session"].(domain.Object)
		if row["id"] != session {
			return nil, domain.ErrRetrieval
		}
	} else {
		asset, _ := result["asset"].(domain.Object)
		if asset["knowledge_space_id"] != grant.Space {
			return nil, domain.ErrRetrieval
		}
	}
	return result, nil
}

// Completion is safe only if the current request's exact bytes were saved
// for this tenant, space and session. Never retry denials or other failures.
func (s *Service) canCompleteSmallUpload(ctx context.Context, g domain.SpaceGrant, file domain.SpaceUpload, cause error) bool {
	var failure *domain.ProductFailure
	if !errors.As(cause, &failure) || (failure.Status != 0 && failure.Status != 503) || failure.Details["code"] != "KNOWLEDGE_FS_INTERNAL_ERROR" || uuid.Validate(g.Resource) != nil {
		return false
	}
	key := sessionObjectKey(g.Tenant, g.Space, g.Resource)
	obj, err := s.Files.SpaceObject(ctx, key)
	if err != nil || obj.Source != "" || obj.Size != int64(len(file.Body)) {
		return false
	}
	sum := sha256.Sum256(file.Body)
	if obj.Checksum != base64.StdEncoding.EncodeToString(sum[:]) || obj.Metadata["tenant_id"] != g.Tenant ||
		obj.Metadata["knowledge_space_id"] != g.Space || obj.Metadata["upload_session_id"] != g.Resource ||
		obj.Metadata["checksum_sha256_base64"] != obj.Checksum {
		return false
	}
	return s.Files.verifyUploadBytes(ctx, obj) == nil
}

func sessionObjectKey(tenant, space, session string) string {
	return "namespaces/" + tenant + "/spaces/" + space + "/uploads/" + session + "/source"
}

func (f Files) verifyUploadBytes(ctx context.Context, obj domain.SpaceObject) error {
	_, stream, err := f.streamSpaceRecord(ctx, obj)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(stream, obj.Size+1))
	if err != nil {
		return domain.ErrSpaceStorage
	}
	if n != obj.Size || base64.StdEncoding.EncodeToString(digest.Sum(nil)) != obj.Checksum {
		return domain.ErrSpaceChecksum
	}
	return nil
}
