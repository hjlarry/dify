package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type FreeDebits interface {
	DebitFree(context.Context, string, string, string, int64) error
}

type Meter struct {
	SaaS  commercial.SaaSPort
	Store FreeDebits
}

// A charge is per actual invocation, including an intentional workflow retry.
// Settlement retries retain the same reservation and never call the model again.
func (m Meter) fixed(ctx context.Context, model domain.Model, run func(func() error) error) error {
	cost := model.Cost
	if cost == nil || cost.Amount <= 0 || m.SaaS == nil || cost.Bucket != commercial.Trial && cost.Bucket != commercial.Paid {
		return commercial.ErrInvalidQuota
	}
	app, creator := model.AppType, model.CreatedBy
	if app == "" {
		app = "unknown"
	}
	if creator == "" {
		creator = "unknown"
	}
	meta := map[string]string{"source": "llm.invoke", "provider": model.ID.String(), "model": model.Name, "created_by": creator, "app_type": app}
	for key, value := range model.Metering {
		switch key {
		case "source", "agent_run_id", "invocation_id", "agent_mode", "call_index", "app_id", "agent_config_version_kind", "workflow_run_id", "node_execution_id", "trace_id":
			meta[key] = value
		}
	}
	if model.Type != "llm" {
		meta["source"] = "model.invoke"
		meta["model_type"] = model.Type
	}
	r, err := commercial.Reserve(ctx, m.SaaS, commercial.QuotaRequest{TenantID: model.Tenant, Resource: commercial.Credits, Bucket: cost.Bucket, Amount: cost.Amount, RequestID: uuid.NewString(), Meta: meta})
	if err != nil {
		return err
	}
	delivered := false
	err = run(func() error {
		if delivered {
			return nil
		}
		delivered = true
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.Commit(settle, cost.Amount); err != nil {
			if err = r.Commit(settle, cost.Amount); err != nil {
				return errors.Join(domain.ErrSettlement, err)
			}
		}
		return nil
	})
	if !delivered {
		if err == nil {
			err = domain.ErrProtocol
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(err, r.Refund(settle))
	}
	return err
}

func (m Meter) Unary(ctx context.Context, model domain.Model, invoke func() error) error {
	return m.fixed(ctx, model, func(commit func() error) error {
		if err := invoke(); err != nil {
			return err
		}
		return commit()
	})
}

func (m Meter) Language(ctx context.Context, model domain.Model, invoke func(func(domain.Chunk) error) error, emit func(domain.Chunk) error) error {
	if model.Cost == nil || model.Type != "llm" {
		return commercial.ErrInvalidQuota
	}
	if model.Cost.Bucket != "free" {
		return m.fixed(ctx, model, func(commit func() error) error {
			return invoke(func(c domain.Chunk) error {
				if err := commit(); err != nil {
					return err
				}
				return emit(c)
			})
		})
	}
	if m.Store == nil || model.Cost.ProviderRow == "" {
		return commercial.ErrInvalidQuota
	}
	// Token grants are settled against the last cumulative usage. Do not
	// expose a buffered response until the provider's debit succeeds.
	var chunks []domain.Chunk
	var total *int64
	bytes := 0
	if err := invoke(func(c domain.Chunk) error {
		b, err := json.Marshal(c)
		bytes += len(b)
		if err != nil || bytes > 64<<20 || len(chunks) >= 1<<17 {
			return domain.ErrProtocol
		}
		if usage := c.Delta.Usage; usage != nil {
			encoded, err := json.Marshal(usage["total_tokens"])
			if err != nil || json.Unmarshal(encoded, &total) != nil || total == nil || *total < 0 {
				return domain.ErrProtocol
			}
		}
		chunks = append(chunks, c)
		return nil
	}); err != nil {
		return err
	}
	if total == nil {
		return domain.ErrProtocol
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	id := uuid.NewString()
	debit := func() error { return m.Store.DebitFree(settle, model.Tenant, model.Cost.ProviderRow, id, *total) }
	if err := debit(); err != nil {
		if errors.Is(err, commercial.ErrQuotaExceeded) {
			return err
		}
		if err = debit(); err != nil {
			return errors.Join(domain.ErrSettlement, err)
		}
	}
	for _, c := range chunks {
		if err := emit(c); err != nil {
			return err
		}
	}
	return nil
}
