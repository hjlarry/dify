package usecase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"golang.org/x/sync/errgroup"
)

// 1.21.1 prepares verified marketplace runtimes under a temporary daemon
// tenant before attaching them to real workspaces. Use a new identifier on
// each invocation and remove only the installations of the exact packages.
func (s *Service) prepareMigration(ctx context.Context, temporary string, ids []string, policy domain.InstallationPolicy) error {
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(10)
	for _, id := range ids {
		if work.Err() != nil {
			break
		}
		group.Go(func() error {
			body, err := s.Packages.Download(work, id, nil, s.PackageLimit())
			if err != nil {
				return err
			}
			pkg, _, err := s.Daemon.Upload(work, temporary, body, true, false)
			if err != nil {
				return err
			}
			return policy.Check(pkg, id)
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Service) migrationInstalls(ctx context.Context, tenant string, plugins []string) (map[string]domain.Installation, error) {
	found := map[string]domain.Installation{}
	for ids := range slices.Chunk(plugins, 256) {
		rows, err := s.Daemon.ByPluginIDs(ctx, tenant, ids)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			id, _ := row["plugin_id"].(string)
			pkg, _ := row["plugin_unique_identifier"].(string)
			// The batch endpoint returns the raw installation primary key in id.
			key, _ := row["id"].(string)
			if row["tenant_id"] != tenant || !slices.Contains(ids, id) || uuid.Validate(key) != nil || !strings.HasPrefix(pkg, id+":") || found[id].Plugin != "" {
				return nil, domain.ErrProtocol
			}
			found[id] = domain.Installation{InstallationID: key, Plugin: id, Identifier: pkg}
		}
	}
	return found, nil
}

func (s *Service) releaseMigration(ctx context.Context, temporary string, versions map[string]string) error {
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	ids := slices.Sorted(maps.Keys(versions))
	rows, err := s.migrationInstalls(settle, temporary, ids)
	if err != nil {
		return err
	}
	var failures []error
	for _, r := range rows {
		if versions[r.Plugin] != r.Identifier {
			failures = append(failures, domain.ErrProtocol)
			continue
		}
		ok, err := s.Daemon.Uninstall(settle, temporary, r.InstallationID)
		if err != nil || !ok {
			failures = append(failures, domain.ErrDaemon)
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if len(rows) > 0 {
		rest, err := s.migrationInstalls(settle, temporary, ids)
		if err != nil || len(rest) != 0 {
			return domain.ErrDaemon
		}
	}
	return nil
}

func (s *Service) migrateBatches(ctx context.Context, tenant string, identifiers []string, size int) ([]string, error) {
	var failed []string
	for ids := range slices.Chunk(identifiers, size) {
		work, cancel := context.WithTimeout(ctx, max(time.Minute, s.Auth.Config.PluginDaemonTimeout))
		rejected, err := s.installMigrationBatch(work, tenant, ids)
		cancel()
		if err != nil {
			return failed, fmt.Errorf("plugin installation in %s: %w", tenant, err)
		}
		for _, id := range rejected {
			name, _, _ := strings.Cut(id, ":")
			failed = append(failed, name)
		}
	}
	return failed, nil
}

// InstallPluginMigration accepts a preflighted, de-duplicated inventory.
// Missing marketplace entries stay in the operator's unresolved report.
func (s *Service) InstallPluginMigration(ctx context.Context, inventory []domain.PluginInventory, versions map[string]string, workers int) (failed []string, err error) {
	if workers < 1 {
		return nil, domain.ErrInvalid
	}
	if len(versions) == 0 {
		return []string{}, nil
	}
	policy, err := s.InstallationPolicy(ctx, "marketplace")
	if err != nil {
		return nil, err
	}
	ids := slices.Sorted(maps.Values(versions))
	for name, id := range versions {
		if !domain.ValidIdentifier(id) || !strings.HasPrefix(id, name+":") {
			return nil, domain.ErrInvalid
		}
	}
	temporary := uuid.NewString()
	if err = s.prepareMigration(ctx, temporary, ids, policy); err != nil {
		return nil, err
	}
	defer func() {
		if cleanup := s.releaseMigration(ctx, temporary, versions); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("check temporary plugin tenant %s: %w", temporary, cleanup))
		}
	}()
	failed, err = s.migrateBatches(ctx, temporary, ids, 8)
	if err != nil {
		return failed, err
	}
	rejected := map[string]bool{}
	for _, name := range failed {
		rejected[name] = true
	}
	// Each tenant owns exactly one slot and one result. Continue independent
	// tenants after a failure so the report covers the entire input.
	var group errgroup.Group
	group.SetLimit(min(workers, max(1, len(inventory))))
	failures := make([][]string, len(inventory))
	for i, row := range inventory {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			found, e := s.migrationInstalls(ctx, row.Tenant, row.Plugins)
			if e != nil {
				return fmt.Errorf("read installations for %s: %w", row.Tenant, e)
			}
			var fresh []string
			for _, name := range row.Plugins {
				if v := versions[name]; v != "" && !rejected[name] && found[name].Plugin == "" {
					fresh = append(fresh, v)
				}
			}
			failures[i], e = s.migrateBatches(ctx, row.Tenant, fresh, 64)
			return e
		})
	}
	err = group.Wait()
	for _, names := range failures {
		for _, name := range names {
			rejected[name] = true
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	return slices.Sorted(maps.Keys(rejected)), err
}

// EnsureMigrationPlugin installs a missing datasource plugin in one
// workspace. Keep an existing installation even if a newer release exists.
func (s *Service) EnsureMigrationPlugin(ctx context.Context, tenant, plugin, id string) error {
	if !domain.ValidIdentifier(id) || !strings.HasPrefix(id, plugin+":") || uuid.Validate(tenant) != nil {
		return domain.ErrInvalid
	}
	found, err := s.migrationInstalls(ctx, tenant, []string{plugin})
	if err != nil || found[plugin].Plugin != "" {
		return err
	}
	policy, err := s.InstallationPolicy(ctx, "marketplace")
	if err != nil {
		return err
	}
	if _, err = s.resolvePackage(ctx, tenant, "marketplace", id, policy); err != nil {
		return err
	}
	failed, err := s.migrateBatches(ctx, tenant, []string{id}, 1)
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return domain.ErrDaemon
	}
	return nil
}
