package usecase

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The migration operator preloads verified packages once. A retry after a
// dropped response can rejoin an outstanding task for this exact batch.
func (s *Service) installMigrationBatch(ctx context.Context, tenant string, ids []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 64 {
		return nil, domain.ErrInvalid
	}
	want := map[string]bool{}
	req := domain.InstallRequest{Source: "marketplace", IDs: ids}
	for _, id := range ids {
		if !domain.ValidIdentifier(id) || want[id] {
			return nil, domain.ErrInvalid
		}
		want[id] = true
		req.Metas = append(req.Metas, domain.Object{"plugin_unique_identifier": id})
	}
	task, err := s.outstandingInstall(ctx, domain.PluginDefaults{Tenant: tenant, Identifiers: ids})
	if err != nil {
		return nil, err
	}
	if task == "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := s.Daemon.Install(ctx, tenant, req)
		if err != nil {
			return nil, err
		}
		task, err = installTaskID(response)
		if err != nil {
			return nil, err
		}
	}
	defer func() {
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.Store.InvalidatePluginCatalog(settle, tenant)
	}()
	if task == "" {
		return nil, nil
	}
	for {
		status, err := s.Daemon.Task(ctx, tenant, task)
		if err != nil {
			return nil, err
		}
		if status["id"] != task || status["tenant_id"] != tenant {
			return nil, domain.ErrProtocol
		}
		switch status["status"] {
		case "success", "failed":
			failed, pending, err := migrationFailures(status, want)
			if err != nil || !pending {
				return failed, err
			}
		case "pending", "running":
		default:
			return nil, domain.ErrProtocol
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// The daemon marks the batch failed as soon as one plugin fails. Its
// siblings may still be installing. Wait for all their individual states.
func migrationFailures(task domain.Object, want map[string]bool) ([]string, bool, error) {
	plugins, _ := task["plugins"].([]any)
	if len(plugins) != len(want) {
		return nil, false, domain.ErrProtocol
	}
	seen := map[string]bool{}
	pending := false
	var failed []string
	for _, raw := range plugins {
		item, _ := raw.(domain.Object)
		id, _ := item["plugin_unique_identifier"].(string)
		if !want[id] || seen[id] || item["source"] != "marketplace" {
			return nil, false, domain.ErrProtocol
		}
		seen[id] = true
		switch item["status"] {
		case "success":
		case "failed":
			failed = append(failed, id)
		case "pending", "running":
			pending = true
		default:
			return nil, false, domain.ErrProtocol
		}
	}
	if (len(failed) > 0) != (task["status"] == "failed") || pending && task["status"] != "failed" {
		return nil, false, domain.ErrProtocol
	}
	return failed, pending, nil
}
