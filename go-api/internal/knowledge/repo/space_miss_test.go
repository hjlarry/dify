package repo_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestWorkflowMissDelivery(t *testing.T) {
	for _, scenario := range []string{"retry", "revoke", "exhaust", "reject"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			broker := miniredis.RunT(t)
			cache := redis.NewClient(&redis.Options{Addr: broker.Addr()})
			defer func() { _ = cache.Close() }()
			request := domain.SpaceQuery{Caller: domain.Caller{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString(), Role: "end-user", SourceApp: uuid.NewString()}, ControlSpace: uuid.NewString(), Images: []domain.QueryImage{{Grant: "secret-grant"}}, Filters: domain.Object{"private": "secret-filter"}}
			result := domain.SpaceResult{Mode: "fast", Trace: " fallback ", AnswerTrace: " history "}
			if scenario == "retry" {
				result.AnswerTrace = ""
			}
			var issued, sent atomic.Int32
			var traces sync.Map
			var eventID string
			makeWorker := func() *usecase.Service {
				gateway, err := usecase.NewSpaceGateway("http://localhost", func(ctx context.Context, a domain.SpaceAccess) (domain.SpaceGrant, error) {
					if a.Channel != "workflow" || a.Operation != domain.WorkflowMissOperation || a.Caller != request.Caller || a.Control != request.ControlSpace {
						t.Error("wrong scope")
					}
					if issued.Add(1) > 1 && scenario == "revoke" {
						return domain.SpaceGrant{}, domain.ErrSpaceDenied
					}
					return domain.SpaceGrant{SpaceAccess: a, Space: "space", Trace: uuid.NewString(), Token: "secret-token"}, nil
				}, nil)
				if err != nil {
					t.Fatal(err)
				}
				return &usecase.Service{Spaces: gateway, Store: &repo.Store{Cache: cache, Prefix: "test"}, SendMiss: func(ctx context.Context, g domain.SpaceGrant, m domain.RetrievalMiss) error {
					if _, seen := traces.LoadOrStore(g.Trace, true); seen {
						t.Error("reused a grant")
					}
					n := sent.Add(1)
					if m.EventID != eventID || m.Query != "查询" || m.Mode != "fast" || (m.Trace == "fallback") != (scenario == "retry") || (m.Trace == "history") != (scenario != "retry") {
						t.Error(m)
					}
					if scenario == "reject" {
						return domain.ErrSpaceRequest
					}
					if n == 1 || scenario == "exhaust" {
						return domain.ErrRetrieval
					}
					return nil
				}}
			}
			s := makeWorker()
			s.QueueMiss(ctx, request, result)
			request.Query = "  查询  "
			hit := result
			hit.Items = []domain.SpaceItem{{}}
			s.QueueMiss(ctx, request, hit)
			if len(broker.Keys()) != 0 {
				t.Fatal("queued an image-only miss or a hit")
			}
			s.QueueMiss(ctx, request, result)
			const queue = "test:go:knowledge-fs:workflow-misses"
			jobs, err := cache.ZRange(ctx, queue+":due", 0, -1).Result()
			if err != nil || len(jobs) != 1 || sent.Load() != 0 {
				t.Fatal("enqueue", jobs, err)
			}
			eventID = jobs[0]
			for i := range 4 {
				key := queue + ":body:" + eventID
				raw, err := cache.Get(ctx, key).Result()
				var job domain.MissJob
				if err != nil || strings.Contains(raw, "secret-") || json.Unmarshal([]byte(raw), &job) != nil || job.Retries != i || !job.Valid() {
					t.Fatal("invalid job")
				}
				if i > 0 {
					score, err := cache.ZScore(ctx, queue+":due", eventID).Result()
					remaining := time.Until(time.UnixMilli(int64(score)))
					delay := 30 * time.Second << (i - 1)
					if err != nil || remaining > delay || remaining < delay-5*time.Second {
						t.Fatal(i, err, remaining)
					}
					if err := cache.ZAddXX(ctx, queue+":due", redis.Z{Member: eventID, Score: 0}).Err(); err != nil {
						t.Fatal(err)
					}
				}
				w := makeWorker()
				var group sync.WaitGroup
				for range 8 {
					group.Go(func() {
						if err := w.RunMisses(ctx, 5); err != nil {
							t.Error(err)
						}
					})
				}
				group.Wait()
				if issued.Load() != int32(i+1) {
					t.Fatal("issuance count", issued.Load())
				}
				if scenario == "reject" || i == 1 && scenario != "exhaust" {
					break
				}
			}
			want := map[string]int32{"retry": 2, "reject": 1, "revoke": 1, "exhaust": 4}[scenario]
			if sent.Load() != want || len(broker.Keys()) != 0 {
				t.Fatal(sent.Load(), broker.Keys())
			}
		})
	}
}
