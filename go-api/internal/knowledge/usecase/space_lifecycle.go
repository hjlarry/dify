package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type LifecycleStore interface {
	SpaceRepairs(context.Context, int) ([]domain.SpaceRepair, error)
	RepairSpace(context.Context, domain.SpaceRepair, domain.RemoteSpace) error
	ClaimLifecycle(context.Context, bool, int) (*domain.LifecycleCommand, error)
	RecoverDeletion(context.Context, domain.LifecycleCommand, domain.RemoteSpace) error
	SettleLifecycle(context.Context, domain.LifecycleCommand, domain.LifecycleResult) error
}

type LifecycleRemote interface {
	List(context.Context, string, string) ([]domain.RemoteSpace, error)
	Provision(context.Context, domain.ProvisionRequest) (domain.RemoteSpace, error)
	Delete(context.Context, domain.DeletionRequest) (domain.DeletionProgress, error)
	Revoke(context.Context, domain.RevokeRequest) (domain.RevokeAck, error)
}

type SpaceLifecycle struct {
	Store               LifecycleStore
	Remote              LifecycleRemote
	Enabled             bool
	Batch, LeaseSeconds int
}

// The persisted v1 envelope belongs to Dify. Only the fields explicitly
// chosen for the operation are passed on to the external service.
type lifecyclePayload struct {
	Schema          int           `json:"schema_version"`
	Key             string        `json:"idempotency_key"`
	Expected        *int64        `json:"expected_revision"`
	ProvisioningKey string        `json:"provisioning_key"`
	Name            string        `json:"name"`
	Slug            string        `json:"slug"`
	Description     *string       `json:"description"`
	Icon            *string       `json:"icon"`
	Model           domain.Object `json:"model_intent"`
	Profile         domain.Object `json:"profile_intent"`
	Remote          string        `json:"knowledge_space_id"`
	Event           string        `json:"event_id"`
	Grant           string        `json:"grant_id"`
	Reason          string        `json:"reason_code"`
	Sequence        int64         `json:"revoke_sequence"`
}

func (w *SpaceLifecycle) RunBatch(ctx context.Context) error {
	if w.Store == nil || w.Remote == nil || w.Batch < 1 || w.Batch > 1000 || w.LeaseSeconds < 1 || w.LeaseSeconds > 600 {
		return domain.ErrProductOperation
	}
	for range w.Batch {
		c, err := w.Store.ClaimLifecycle(ctx, w.Enabled, w.LeaseSeconds)
		if err != nil {
			return err
		}
		if c == nil {
			break
		}
		attempt, cancel := context.WithDeadline(ctx, c.Expires)
		result, err := w.dispatch(attempt, c)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, domain.ErrLifecycleLease) {
			continue
		}
		if err != nil {
			result = lifecycleFailure(err)
		}
		if err = w.Store.SettleLifecycle(ctx, *c, result); err != nil && !errors.Is(err, domain.ErrLifecycleLease) {
			return err
		}
	}
	return w.reconcile(ctx)
}

// Only a confirmed remote provisioning key can restore a missing receipt.
// Isolate a failed namespace so unrelated cleanup can still proceed.
func (w *SpaceLifecycle) reconcile(ctx context.Context) error {
	rows, err := w.Store.SpaceRepairs(ctx, w.Batch)
	if err != nil {
		return err
	}
	var failures error
	namespaces := map[string]map[string]domain.RemoteSpace{}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		var match domain.RemoteSpace
		if row.State == "provisioning" {
			spaces, seen := namespaces[row.Tenant]
			if !seen {
				entries, err := w.Remote.List(ctx, row.Tenant, row.Control)
				spaces = map[string]domain.RemoteSpace{}
				namespaces[row.Tenant] = spaces
				if err != nil {
					failures = errors.Join(failures, err)
					continue
				}
				for _, item := range entries {
					spaces[item.ProvisioningKey] = item
				}
			}
			var ok bool
			match, ok = spaces[row.ProvisioningKey]
			if !ok {
				continue
			}
		}
		if err := w.Store.RepairSpace(ctx, row, match); err != nil {
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func lifecycleFailure(err error) domain.LifecycleResult {
	var status domain.SpaceRejection
	switch {
	case errors.As(err, &status):
		return domain.LifecycleResult{Code: fmt.Sprintf("KNOWLEDGE_FS_HTTP_%d", int(status)), Message: fmt.Sprintf("KnowledgeFS lifecycle request returned HTTP %d", int(status))}
	case errors.Is(err, domain.ErrProductRequest):
		return domain.LifecycleResult{Code: "KNOWLEDGE_FS_REQUEST_INVALID", Message: "Invalid KnowledgeFS lifecycle payload"}
	case errors.Is(err, domain.ErrRetrieval):
		return domain.LifecycleResult{Code: "KNOWLEDGE_FS_RESPONSE_INVALID", Message: "KnowledgeFS returned an invalid lifecycle response"}
	default:
		return domain.LifecycleResult{Code: "KNOWLEDGE_FS_REQUEST_FAILED", Message: "KnowledgeFS lifecycle request failed"}
	}
}

func (w *SpaceLifecycle) dispatch(ctx context.Context, c *domain.LifecycleCommand) (domain.LifecycleResult, error) {
	var result domain.LifecycleResult
	t := c.Target
	if c.Operation == "provision" && (t.State != "provisioning" || t.OperationID != c.OperationID) || c.Operation == "delete" && t.State == "deleted" {
		return result, nil
	}
	if c.Operation != "provision" && c.Operation != "delete" && c.Operation != "revoke" {
		return domain.LifecycleResult{Code: "UNSUPPORTED_OPERATION", Message: "Unsupported KnowledgeFS lifecycle operation"}, nil
	}
	var p lifecyclePayload
	if c.Schema != 1 || json.Unmarshal(c.Payload, &p) != nil || p.Schema != 1 || p.Key == "" || p.Key != c.IdempotencyKey || p.Expected == nil || *p.Expected < 0 {
		return result, domain.ErrProductRequest
	}
	if c.Operation != "revoke" && (p.ProvisioningKey == "" || p.ProvisioningKey != t.ProvisioningKey) {
		return result, domain.ErrProductRequest
	}
	switch c.Operation {
	case "provision":
		if !w.Enabled || *p.Expected != 0 || p.Name == "" || p.Slug == "" {
			return result, domain.ErrProductRequest
		}
		remote, err := w.Remote.Provision(ctx, domain.ProvisionRequest{LifecycleBinding: c.LifecycleBinding, ProvisioningKey: p.ProvisioningKey, Name: p.Name, Slug: p.Slug, Description: p.Description, Icon: p.Icon, Model: p.Model, Profile: p.Profile})
		if err != nil {
			return result, err
		}
		result.Provision = &remote
	case "delete":
		return w.deleteSpace(ctx, c, p)
	case "revoke":
		if p.Event != c.OperationID || p.Sequence < 1 || p.Remote == "" || p.Remote != t.Remote || p.Grant == "" || p.Reason == "" {
			return result, domain.ErrProductRequest
		}
		if t.Deleted(p.Remote, false) {
			return result, nil
		}
		ack, err := w.Remote.Revoke(ctx, domain.RevokeRequest{LifecycleBinding: c.LifecycleBinding, Remote: p.Remote, Grant: p.Grant, Event: p.Event, Reason: p.Reason, Sequence: p.Sequence})
		if errors.Is(err, domain.ErrRemoteSpaceDeleted) && t.Deleted(p.Remote, true) {
			result.RemoteDeleted = true
			return result, nil
		}
		if err != nil {
			return result, err
		}
		if ack.State != "revoked" || ack.Sequence < p.Sequence {
			result.Code = "REMOTE_REVOKE_WATERMARK_LAG"
			result.Message = "KnowledgeFS grant revoke acknowledgment is below the command watermark"
		}
	}
	return result, nil
}

func (w *SpaceLifecycle) deleteSpace(ctx context.Context, c *domain.LifecycleCommand, p lifecyclePayload) (domain.LifecycleResult, error) {
	var result domain.LifecycleResult
	t := &c.Target
	if t.State != "deleting" || t.OperationID != c.OperationID || p.Remote != "" && p.Remote != t.Remote {
		return result, domain.ErrLifecycleLease
	}
	if t.Remote == "" {
		if !w.Enabled && t.Unattempted {
			return domain.LifecycleResult{CancelProvision: true}, nil
		}
		spaces, err := w.Remote.List(ctx, c.Tenant, c.Control)
		if err != nil {
			return result, err
		}
		for _, remote := range spaces {
			if remote.ProvisioningKey != t.ProvisioningKey {
				continue
			}
			if err := w.Store.RecoverDeletion(ctx, *c, remote); err != nil {
				return result, err
			}
			t.Remote, t.Revision = remote.ID, remote.Revision
			break
		}
		if t.Remote == "" {
			if !w.Enabled {
				return domain.LifecycleResult{CancelProvision: true, RemoteAbsent: true}, nil
			}
			return domain.LifecycleResult{Code: "KNOWLEDGE_FS_SPACE_NOT_FOUND", Message: "KnowledgeFS deletion identity could not be recovered"}, nil
		}
	}
	progress, err := w.Remote.Delete(ctx, domain.DeletionRequest{LifecycleBinding: c.LifecycleBinding, Remote: t.Remote, ProvisioningKey: t.ProvisioningKey, Revision: t.Revision})
	if err != nil {
		return result, err
	}
	result.Deletion = &progress
	if progress.Phase != "completed" {
		result.Code = "REMOTE_DELETION_PENDING"
		result.Message = "KnowledgeFS deletion is " + progress.Phase
	}
	return result, nil
}
