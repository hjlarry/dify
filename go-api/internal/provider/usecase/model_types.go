package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type ModelTypeStore interface {
	ModelTypeTenants(context.Context, string, []string) ([]string, error)
	ModelTypeGroups(context.Context, string, string, []string) ([]domain.ModelTypeKey, error)
	MigrateModelTypeGroup(context.Context, domain.ModelTypeKey, bool) (domain.ModelTypePlan, error)
}

type ModelTypeMigration struct {
	Store                  ModelTypeStore
	Apply                  bool
	Concurrency            int
	Tables, Types, Tenants []string
}

type modelAudit struct {
	mu              sync.Mutex
	out             *json.Encoder
	skipped, failed int
}

func (a *modelAudit) emit(event, message string, attrs domain.Object) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch event {
	case "cache_delete_failed":
		a.failed++
	case "lock_timeout_skipped":
		a.skipped++
	}
	return a.out.Encode(domain.Object{"event": event, "message": message, "attrs": attrs, "ts": time.Now().UTC().Format("2006-01-02T15:04:05.000000")})
}

func (m *ModelTypeMigration) Validate() error {
	if m.Concurrency < 1 {
		return domain.ErrInvalid
	}
	tables := []string{domain.ModelRows, domain.DefaultRows, domain.SettingRows, domain.CredentialRows}
	if len(m.Tables) == 0 {
		m.Tables = tables
	}
	for _, table := range m.Tables {
		if !slices.Contains(tables, table) {
			return fmt.Errorf("unsupported model migration table %q", table)
		}
	}
	if len(m.Types) == 0 {
		m.Types = []string{"llm", "text-embedding", "rerank"}
	}
	for _, kind := range m.Types {
		names := domain.TypeNames(kind)
		if len(names) != 2 {
			return fmt.Errorf("unsupported model type %q", kind)
		}
	}
	return nil
}

func (m ModelTypeMigration) Run(ctx context.Context, w io.Writer) error {
	if err := m.Validate(); err != nil {
		return err
	}
	aliases := make([]string, len(m.Types))
	for i, kind := range m.Types {
		aliases[i] = domain.TypeNames(kind)[1]
	}
	audit := &modelAudit{out: json.NewEncoder(w)}
	run := func(tenants, tables []string) error {
		group, work := errgroup.WithContext(ctx)
		group.SetLimit(min(m.Concurrency, len(tenants)))
		for _, tenant := range tenants {
			if work.Err() != nil {
				break
			}
			group.Go(func() error { return m.tenant(work, audit, tenant, tables, aliases) })
		}
		if err := group.Wait(); err != nil {
			return err
		}
		return ctx.Err()
	}
	// An explicitly empty input file must never cause global discovery.
	if m.Tenants != nil {
		if err := run(m.Tenants, m.Tables); err != nil {
			return err
		}
	} else {
		for _, table := range m.Tables {
			tenants, err := m.Store.ModelTypeTenants(ctx, table, aliases)
			if err != nil {
				return err
			}
			if err = run(tenants, []string{table}); err != nil {
				return err
			}
		}
	}
	if audit.skipped != 0 || audit.failed != 0 {
		return fmt.Errorf("model migration skipped %d locked groups and failed to invalidate %d cache entries", audit.skipped, audit.failed)
	}
	return nil
}

func (m ModelTypeMigration) tenant(ctx context.Context, a *modelAudit, tenant string, tables, aliases []string) error {
	base := domain.Object{"tenant_id": tenant, "apply": m.Apply}
	start := maps.Clone(base)
	start["tables"], start["model_types"] = tables, m.Types
	if err := a.emit("tenant_started", "Started tenant migration.", start); err != nil {
		return err
	}
	for _, table := range tables {
		attrs := maps.Clone(base)
		attrs["table_name"] = table
		if err := a.emit("table_started", "Started table migration.", attrs); err != nil {
			return err
		}
		groups, err := m.Store.ModelTypeGroups(ctx, tenant, table, aliases)
		if err != nil {
			return err
		}
		for _, key := range groups {
			if err := ctx.Err(); err != nil {
				return err
			}
			plan, err := m.Store.MigrateModelTypeGroup(ctx, key, m.Apply)
			if err != nil {
				logErr := a.emit("group_failed", "Could not migrate model group.", domain.Object{"tenant_id": tenant, "apply": m.Apply, "table_name": table, "id": key.ID})
				return errors.Join(err, logErr)
			}
			if err = a.group(key, plan, m.Apply); err != nil {
				return err
			}
		}
		attrs["processed_groups"] = len(groups)
		if err = a.emit("table_completed", "Completed table migration.", attrs); err != nil {
			return err
		}
	}
	return a.emit("tenant_completed", "Completed tenant migration.", base)
}

func (a *modelAudit) group(k domain.ModelTypeKey, p domain.ModelTypePlan, apply bool) error {
	key := domain.Object{"tenant_id": k.Tenant, "model_type": k.Kind}
	if k.Table != domain.DefaultRows {
		key["provider_name"], key["model_name"] = k.Provider, k.Model
	}
	if k.Table == domain.CredentialRows {
		key["credential_name"] = k.Credential
	}
	common := domain.Object{"tenant_id": k.Tenant, "table_name": k.Table, "business_key": key, "tx_id": uuid.NewString(), "apply": apply}
	emit := func(event, message string, fields domain.Object) error {
		attrs := maps.Clone(common)
		maps.Copy(attrs, fields)
		return a.emit(event, message, attrs)
	}
	if p.Locked {
		return emit("lock_timeout_skipped", "Skipped transaction because row lock timed out.", domain.Object{"id": k.ID})
	}
	if p.Winner.ID == "" {
		return nil
	}
	losers := make([]string, len(p.Losers))
	for i, row := range p.Losers {
		losers[i] = row.ID
	}
	for _, ref := range p.Links {
		err := emit("row_updated", "Updated row values during canonicalization.", domain.Object{"table_name": domain.ModelRows, "id": ref.ID,
			"old_values": domain.Object{"credential_id": ref.Credential}, "new_values": domain.Object{"credential_id": p.Winner.ID},
			"rewrite_source": domain.Object{"rewrite_kind": "credential_reference", "winner_credential_id": p.Winner.ID, "loser_credential_ids": losers}})
		if err != nil {
			return err
		}
	}
	for _, row := range p.Losers {
		if err := emit("row_deleted", "Deleted loser row during canonicalization.", domain.Object{"id": row.ID, "merge_winner_id": p.Winner.ID, "row": row.Original}); err != nil {
			return err
		}
	}
	if p.Winner.Kind != k.Kind {
		err := emit("row_updated", "Updated row values during canonicalization.", domain.Object{"id": p.Winner.ID, "old_values": domain.Object{"model_type": p.Winner.Kind}, "new_values": domain.Object{"model_type": k.Kind}})
		if err != nil {
			return err
		}
	}
	event, message := "cache_delete_planned", "Planned cache deletion."
	if apply {
		event, message = "cache_deleted", "Deleted related cache entry."
	}
	if p.CacheFailed {
		event, message = "cache_delete_failed", "Failed to delete related cache entry."
	}
	for _, id := range p.CacheIDs(k) {
		if err := emit(event, message, domain.Object{"id": id, "table_name": domain.ModelRows, "cache_type": "provider_model"}); err != nil {
			return err
		}
	}
	ids := append(losers, p.Winner.ID)
	slices.Sort(ids)
	return emit("group_processed", "Processed business-key group during canonicalization.", domain.Object{"group_row_ids": ids})
}
