package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type upgradeProviderKey struct{ source, item string }
type upgradeIndex struct {
	ids, assets map[string]domain.Object
	sources     map[upgradeProviderKey]domain.Object
}

func (s *Service) upgradeIndex(ctx context.Context, t ProductTarget) (upgradeIndex, error) {
	idx := upgradeIndex{map[string]domain.Object{}, map[string]domain.Object{}, map[upgradeProviderKey]domain.Object{}}
	err := s.upgradePages(ctx, t, "listLogicalDocuments", "LogicalDocumentListResponse", "50", func(v domain.Object) {
		idx.ids[productText(v, "id")] = v
		active, _ := v["active"].(domain.Object)
		if asset := productText(active, "document_asset_id"); asset != "" {
			idx.assets[asset] = v
		}
		if source, item := productText(v, "source_id"), productText(v, "provider_item_id"); source != "" && item != "" {
			idx.sources[upgradeProviderKey{source, item}] = v
		}
	})
	return idx, err
}

func (i upgradeIndex) find(d domain.UpgradeTarget) domain.Object {
	if row := i.ids[d.Logical]; row != nil {
		return row
	}
	if d.Asset != "" {
		return i.assets[d.Asset]
	}
	return i.sources[upgradeProviderKey{d.Source, d.ProviderItem}]
}

func (s *Service) RunUpgradeReconciliation(ctx context.Context, batch int) error {
	for range batch {
		j, err := s.Store.ClaimUpgradeReconciliation(ctx)
		if err != nil || j == nil {
			return err
		}
		work, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err = s.reconcileUpgrade(work, j)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		release := s.Store.ReleaseUpgradeReconciliation(ctx, j)
		if release != nil && !errors.Is(release, domain.ErrLifecycleLease) {
			return release
		}
		if err != nil && !errors.Is(err, domain.ErrLifecycleLease) {
			return err
		}
	}
	return nil
}

func (s *Service) reconcileUpgrade(ctx context.Context, j *domain.UpgradeReconciliation) error {
	t := ConsoleProduct(j.Tenant, j.Owner, j.Control)
	index, err := s.upgradeIndex(ctx, t)
	if err != nil {
		return err
	}
	for _, d := range j.Documents {
		if err = s.applyUpgradeDocument(ctx, j, t, d, index.find(d)); err != nil {
			return err
		}
	}
	return nil
}

// Persist identity and availability before applying metadata. A failed
// patch must neither block retrieval nor undo a subsequent user change.
func (s *Service) applyUpgradeDocument(ctx context.Context, j *domain.UpgradeReconciliation, t ProductTarget, d domain.UpgradeTarget, row domain.Object) error {
	p := domain.UpgradeProgress{Item: d.ID, Logical: d.Logical}
	record := func() error { return s.Store.RecordUpgradeDocument(ctx, j, p) }
	wait := func(message string) error { p.Failure = message; return record() }
	finish := func() error { p.Finished = true; return record() }
	const invisible = "The new logical document is not visible yet"
	if row == nil {
		if p.Logical == "" && d.Asset != "" {
			id, err := s.resolveUpgradeDocument(ctx, t, d.Asset)
			if err != nil {
				return wait(invisible)
			}
			p.Logical = id
			if err = record(); err != nil {
				return err
			}
		}
		if p.Logical == "" {
			return wait(invisible)
		}
		current, err := s.ReadProduct(ctx, t, "getLogicalDocument", p.Logical, domain.ProductCall{}, "LogicalDocumentResponse")
		if errors.Is(err, domain.SpaceRejection(404)) && s.upgradeDocumentDeleted(ctx, t, p.Logical) {
			return finish()
		}
		if err != nil || current["id"] != p.Logical {
			return wait(invisible)
		}
		row = current
	}
	logical := productText(row, "id")
	if uuid.Validate(logical) != nil {
		return wait(invisible)
	}
	if p.Logical != logical {
		p.Logical = logical
		if err := record(); err != nil {
			return err
		}
	}
	if !d.Applied {
		if row["enabled"] != d.Enabled {
			cmd := ProductWrite{Operation: "updateLogicalDocumentAvailability", Input: "DocumentAvailabilityPayload", Reply: "LogicalDocumentResponse"}
			updated, err := s.WriteProduct(ctx, t, cmd, logical, domain.Object{"enabled": d.Enabled, "expected_row_version": row["row_version"]}, domain.ProductCall{})
			if err != nil || updated["id"] != logical || updated["enabled"] != d.Enabled {
				return wait("The document availability could not be restored")
			}
			row = updated
		}
		p.Available = true
		if err := record(); err != nil {
			return err
		}
	}
	patch, err := domain.UpgradeMetadata(j.Config, d.Metadata)
	if err != nil {
		return wait(err.Error())
	}
	if len(patch) > 0 {
		// Publication compares the logical row version captured by the
		// compiler. An early metadata write invalidates that candidate.
		// Availability above still applies immediately, even with no revision.
		if row["enabled"] == true && row["status"] == "pending" && row["active"] == nil {
			task, _ := row["latest_task"].(domain.Object)
			switch task["state"] {
			case "failed", "canceled", "completed":
			default:
				return wait("The new document is still being published")
			}
		}
		cmd := ProductWrite{Operation: "updateDocumentMetadata", Input: "DocumentMetadataPayload", Reply: "LogicalDocumentResponse"}
		result, err := s.WriteProduct(ctx, t, cmd, logical, domain.Object{"expected_row_version": row["row_version"], "patch": patch}, domain.ProductCall{})
		if err != nil || result["id"] != logical {
			return wait("The document metadata could not be restored")
		}
	}
	return finish()
}

// A filtered page or 404 is not durable deletion evidence. Verify the
// completed receipt for this exact logical document in the same space.
func (s *Service) upgradeDocumentDeleted(ctx context.Context, t ProductTarget, logical string) bool {
	var tasks []domain.Object
	err := s.upgradePages(ctx, t, "listBackgroundTasks", "BackgroundTaskListResponse", "100", func(task domain.Object) {
		if task["operation"] == "document_delete" && task["document_id"] == logical {
			tasks = append(tasks, task)
		}
	})
	if err != nil {
		return false
	}
	for _, task := range tasks {
		id := productText(task, "id")
		receipt, err := s.ReadProduct(ctx, t, "getDeletionJob", id, domain.ProductCall{}, "DurableDeletionJobResponse")
		if err == nil && receipt["id"] == id && receipt["knowledge_space_id"] == task["knowledge_space_id"] && receipt["target_type"] == "logical_document" && receipt["target_id"] == logical && receipt["run_state"] == "completed" && receipt["checkpoint"] == "completed" {
			return true
		}
	}
	return false
}
