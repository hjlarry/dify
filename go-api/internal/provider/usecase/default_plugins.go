package usecase

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

const maxDefaultPolls = 60

// The daemon can accept an install even if the worker does not receive the
// task ID. Rejoin only an outstanding marketplace task for this exact set.
func (s *Service) outstandingInstall(ctx context.Context, job domain.PluginDefaults) (string, error) {
	for page := 1; ; page++ {
		tasks, err := s.Daemon.Tasks(ctx, job.Tenant, page, 100)
		if err != nil {
			return "", err
		}
		for _, task := range tasks {
			if task["tenant_id"] != job.Tenant || (task["status"] != "pending" && task["status"] != "running") {
				continue
			}
			plugins, _ := task["plugins"].([]any)
			if len(plugins) != len(job.Identifiers) {
				continue
			}
			found := make(map[string]bool)
			for _, item := range plugins {
				p, _ := item.(domain.Object)
				id, _ := p["plugin_unique_identifier"].(string)
				if p["source"] == "marketplace" && slices.Contains(job.Identifiers, id) {
					found[id] = true
				}
			}
			id, _ := task["id"].(string)
			if len(found) == len(job.Identifiers) && uuid.Validate(id) == nil {
				return id, nil
			}
		}
		if len(tasks) < 100 {
			return "", nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
}

func (s *Service) installDefaultPlugins(ctx context.Context, j *domain.PluginDefaults) (string, error) {
	if len(j.Identifiers) == 0 {
		for _, id := range j.PluginIDs {
			if !domain.ValidPluginID(id) {
				return "", domain.ErrInvalid
			}
		}
		latest, err := s.Packages.Latest(ctx, j.PluginIDs)
		if err != nil {
			return "", err
		}
		byID := map[string]string{}
		for _, pkg := range latest {
			if pkg.Status == "active" && pkg.Valid() {
				byID[pkg.PluginID] = pkg.Identifier
			}
		}
		for _, plugin := range j.PluginIDs {
			if id := byID[plugin]; id != "" {
				j.Identifiers = append(j.Identifiers, id)
			}
		}
		if len(j.Identifiers) == 0 {
			return "", nil
		}
		if len(j.Identifiers) > 64 {
			return "", domain.ErrInvalid
		}
		if err = s.Store.PinDefaultPackages(ctx, *j, j.Identifiers); err != nil {
			return "", err
		}
	} else {
		id, err := s.outstandingInstall(ctx, *j)
		if id != "" || err != nil {
			return id, err
		}
	}
	out, err := s.Install(ctx, domain.Scope{Tenant: j.Tenant}, "marketplace", false, Install{IDs: j.Identifiers})
	if err != nil {
		return "", err
	}
	return installTaskID(out)
}

func installTaskID(out domain.Object) (string, error) {
	all, ok := out["all_installed"].(bool)
	id, _ := out["task_id"].(string)
	if !ok || !all && uuid.Validate(id) != nil {
		return "", domain.ErrProtocol
	}
	if all {
		return "", nil
	}
	return id, nil
}

func (s *Service) retryDefaults(ctx context.Context, j domain.PluginDefaults, reason string, cause error) error {
	if errors.Is(cause, domain.ErrDefaultLease) {
		return cause
	}
	if j.Attempt > maxDefaultPolls || errors.Is(cause, domain.ErrInvalid) || errors.Is(cause, domain.ErrForbidden) {
		if err := s.Store.FinishPluginDefaults(ctx, j, nil, reason); err != nil {
			return err
		}
		return errors.New(reason)
	}
	if err := s.Store.RetryPluginDefaults(ctx, j); err != nil {
		return err
	}
	return cause
}

// ProcessPluginDefaults advances one workspace. Pending installs release the
// worker slot between polls. A terminal failed task still allows valid model
// preferences to be recorded, as in 1.21.1.
func (s *Service) ProcessPluginDefaults(ctx context.Context) (bool, error) {
	if !s.Auth.Config.Marketplace {
		return false, nil
	}
	j, err := s.Store.ClaimPluginDefaults(ctx)
	if err != nil || j == nil {
		return false, err
	}
	op, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	failure := ""
	if j.Task == "" {
		task, err := s.installDefaultPlugins(op, j)
		if err != nil {
			return true, s.retryDefaults(ctx, *j, "default plugin installation failed", err)
		}
		if len(j.Identifiers) == 0 {
			return true, s.Store.FinishPluginDefaults(ctx, *j, nil, "")
		}
		if task != "" {
			return true, s.Store.AwaitDefaultInstall(ctx, *j, task)
		}
	} else {
		task, err := s.Daemon.Task(op, j.Tenant, j.Task)
		if err != nil {
			return true, s.retryDefaults(ctx, *j, "default plugin task unavailable", err)
		}
		if task["id"] != j.Task || task["tenant_id"] != j.Tenant {
			return true, s.retryDefaults(ctx, *j, "unexpected default plugin task", domain.ErrInvalid)
		}
		switch task["status"] {
		case "pending", "running":
			return true, s.retryDefaults(ctx, *j, "default plugin installation timed out", nil)
		case "failed":
			failure = "default plugin installation failed"
		case "success":
		default:
			return true, s.retryDefaults(ctx, *j, "unknown default plugin task status", domain.ErrProtocol)
		}
		s.Store.InvalidatePluginCatalog(ctx, j.Tenant)
	}
	models, err := s.workspaceDefaults(op, j.Tenant)
	if err != nil && failure == "" {
		failure = "default model configuration failed"
	}
	if err = s.Store.FinishPluginDefaults(ctx, *j, models, failure); err != nil {
		return true, err
	}
	if failure != "" {
		return true, errors.New(failure)
	}
	return true, nil
}

func (s *Service) RunPluginDefaults(ctx context.Context, logger *slog.Logger) error {
	for ctx.Err() == nil {
		worked, err := s.ProcessPluginDefaults(ctx)
		if err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "workspace plugin initialization did not complete")
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}
