package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestToolModelLog(t *testing.T) {
	ctx, pool := t.Context(), pgtest.Open(t)
	s := repo.Store{Pool: pool}
	tenant, user := uuid.NewString(), uuid.NewString()
	req := domain.LLMRequest{
		Model:      domain.Model{Dispatch: domain.Dispatch{Tenant: tenant, User: user, ID: domain.ID{Plugin: "langgenius/demo", Name: "demo"}, Credentials: domain.Credentials{"secret": "do-not-store"}}, Type: "llm", Name: "chat"},
		Parameters: domain.Object{"temperature": 0.8, "top_p": 0.8},
		Messages:   []domain.Object{{"role": "user", "content": "内容"}},
	}
	id, err := s.StartToolModel(ctx, req, "builtin", "webscraper", 12)
	if err != nil {
		t.Fatal(err)
	}
	result := domain.ModelResult{Text: "摘要", Usage: domain.Object{
		"completion_tokens": 8, "completion_unit_price": "0.0123", "completion_price_unit": "0.001",
		"latency": 1.25, "total_price": "0.0000984", "currency": "CNY",
	}}
	if err := s.FinishToolModel(ctx, uuid.NewString(), id, result); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	var valid bool
	err = pool.QueryRow(ctx, `SELECT user_id=$2 AND tenant_id=$3 AND provider='langgenius/demo/demo'
  AND tool_type='builtin' AND tool_name='webscraper'
  AND model_parameters::jsonb='{"temperature":0.8,"top_p":0.8}'::jsonb
  AND prompt_messages::jsonb='[{"content":"内容","role":"user"}]'::jsonb
  AND prompt_tokens=12 AND model_response='' AND answer_tokens=0 AND total_price=0
  AND answer_price_unit=0 AND currency='USD'
  FROM tool_model_invokes WHERE id=$1`, id, user, tenant).Scan(&valid)
	if err != nil || !valid {
		t.Fatalf("initial log: %v %v", valid, err)
	}
	if err := s.FinishToolModel(ctx, tenant, id, result); err != nil {
		t.Fatal(err)
	}
	err = pool.QueryRow(ctx, `SELECT model_response='摘要' AND prompt_tokens=12 AND answer_tokens=8
  AND answer_unit_price=0.0123 AND answer_price_unit=0.001 AND provider_response_latency=1.25
  AND total_price=0.0000984 AND currency='CNY' FROM tool_model_invokes WHERE id=$1`, id).Scan(&valid)
	if err != nil || !valid {
		t.Fatalf("completed log: %v %v", valid, err)
	}
	id, err = s.StartToolModel(ctx, req, "plugin", "plugin", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT tool_type='plugin' AND tool_name='plugin' AND model_response='' AND prompt_tokens=5 FROM tool_model_invokes WHERE id=$1`, id).Scan(&valid); err != nil || !valid {
		t.Fatal(err, valid)
	}
	if _, err := s.StartToolModel(ctx, req, "unexpected", "plugin", 0); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.StartToolModel(ctx, req, "builtin", "webscraper", -1); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
}
