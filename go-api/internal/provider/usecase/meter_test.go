package usecase_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type modelPool struct {
	commercial.CommunityPorts
	balance  commercial.Balance
	plan     string
	denied   bool
	failures int
	holds    []commercial.QuotaRequest
	commits  []commercial.UsageReport
	released int
}

func (b *modelPool) Reserve(_ context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	b.holds = append(b.holds, q)
	return commercial.QuotaCheckResult{Allowed: !b.denied, ReservationID: q.RequestID}, nil
}
func (b *modelPool) ReportUsage(_ context.Context, r commercial.UsageReport) error {
	b.commits = append(b.commits, r)
	if b.failures > 0 {
		b.failures--
		return context.DeadlineExceeded
	}
	return nil
}
func (b *modelPool) Release(context.Context, commercial.UsageReport) error { b.released++; return nil }

func TestHostedCreditDelivery(t *testing.T) {
	ctx := t.Context()
	b := &modelPool{failures: 1}
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "dispatch/rerank/invoke" {
			mock.Send(w, domain.Object{"docs": []any{}})
			return
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
		}
	})
	c, err := adapter.New(daemon.URL, mock.Key, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	meter := usecase.Meter{SaaS: b}
	c.Meter = meter
	id, _ := domain.ParseID(mock.Provider)
	m := domain.Model{Dispatch: domain.Dispatch{ID: id, Identifier: mock.Identifier, Tenant: uuid.NewString(), User: uuid.NewString()}, Type: "llm", Name: "test-chat", CreatedBy: "app", AppType: "workflow", Cost: &domain.Cost{Bucket: "paid", Amount: 3}}
	seen := 0
	req := domain.LLMRequest{Model: m, Stream: true}
	_, err = domain.Complete(ctx, c, req, func(chunk domain.Chunk) error {
		if len(b.commits) != 2 {
			t.Fatal("released before confirming debit")
		}
		seen++
		return nil
	})
	if err != nil || seen != 2 || len(b.holds) != 1 || b.holds[0].Bucket != "paid" || b.holds[0].Amount != 3 || b.holds[0].Meta["app_type"] != "workflow" || len(b.commits) != 2 || b.commits[0].ReservationID != b.commits[1].ReservationID || b.commits[0].ActualAmount != 3 || b.released != 0 {
		t.Fatal(err, seen, b)
	}
	req.Metering = map[string]string{"source": "agent_llm_gateway", "call_index": "2", "app_type": "forged", "private": "hidden"}
	b.failures = 2
	err = c.InvokeLLM(ctx, req, func(domain.Chunk) error { t.Error("unsettled output"); return nil })
	if !errors.Is(err, domain.ErrSettlement) || b.released != 0 {
		t.Fatal(err, b)
	}
	if meta := b.holds[1].Meta; meta["app_type"] != "workflow" || meta["source"] != "agent_llm_gateway" || meta["call_index"] != "2" || meta["private"] != "" {
		t.Fatal(meta)
	}
	m.Cost = &domain.Cost{Bucket: "trial", Amount: 1}
	m.Type = "rerank"
	if _, err = c.Rerank(ctx, m, "x", []string{"x"}, nil, nil); err != nil || b.holds[2].Bucket != "trial" || b.holds[2].Meta["source"] != "model.invoke" {
		t.Fatal(err, b)
	}
	err = meter.Unary(ctx, m, func() error { return context.Canceled })
	if !errors.Is(err, context.Canceled) || b.released != 1 {
		t.Fatal(err, b)
	}
	b.denied = true
	if err = meter.Unary(ctx, m, func() error { t.Error("invoked after refusal"); return nil }); !errors.Is(err, commercial.ErrQuotaExceeded) || b.released != 1 {
		t.Fatal(err, b)
	}
}

func TestFreeProviderDebits(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	s := &repo.Store{Pool: db}
	tenant, row, request := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO providers(id,tenant_id,provider_name,provider_type,quota_type,quota_limit,quota_used,is_valid) VALUES($1,$2,'demo','system','free',14,0,true)`, row, tenant)
	read := func() int64 {
		var used int64
		if err := db.QueryRow(ctx, "SELECT quota_used FROM providers WHERE id=$1", row).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return used
	}
	results := make(chan error, 20)
	for range cap(results) {
		go func() { results <- s.DebitFree(ctx, tenant, row, request, 5) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if read() != 5 || !errors.Is(s.DebitFree(ctx, tenant, row, request, 6), commercial.ErrSettlementConflict) || s.DebitFree(ctx, uuid.NewString(), row, uuid.NewString(), 1) == nil {
		t.Fatal("debit not scoped")
	}
	m := domain.Model{Dispatch: domain.Dispatch{Tenant: tenant}, Type: "llm", Cost: &domain.Cost{Bucket: "free", ProviderRow: row}}
	meter := usecase.Meter{Store: s}
	call := func(emit func(domain.Chunk) error) error {
		var c domain.Chunk
		c.Delta.Usage = domain.Object{"total_tokens": 2}
		if err := emit(c); err != nil {
			return err
		}
		c.Delta.Usage = domain.Object{"total_tokens": 7}
		return emit(c)
	}
	delivered := 0
	send := func(domain.Chunk) error {
		if read() != 12 {
			t.Fatal("unexpected partial delivery")
		}
		delivered++
		return nil
	}
	if err := meter.Language(ctx, m, call, send); err != nil || delivered != 2 {
		t.Fatal(err, delivered)
	}
	if err := meter.Language(ctx, m, call, send); !errors.Is(err, commercial.ErrQuotaExceeded) || read() != 14 || delivered != 2 {
		t.Fatal(err, delivered)
	}
	if err := meter.Language(ctx, m, func(emit func(domain.Chunk) error) error { return emit(domain.Chunk{}) }, send); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal(err)
	}
}
