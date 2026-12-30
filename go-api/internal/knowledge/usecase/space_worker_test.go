package usecase

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceRetryPolicy(t *testing.T) {
	now := time.Unix(100, 0)
	job := domain.SpaceJob{Delivery: &domain.SpaceDelivery{}}
	for _, r := range []struct {
		ms    int64
		delay time.Duration
	}{{0, time.Second}, {101111, 1111 * time.Millisecond}, {domain.MaxSpaceTime, 24 * time.Hour}} {
		if delay := spaceRetry(job, domain.SpaceOutcome{Outcome: "retry", RunAfter: &r.ms}, nil, now); delay != r.delay {
			t.Fatal(delay)
		}
	}
	for _, out := range []string{"completed", "failed"} {
		if spaceRetry(job, domain.SpaceOutcome{Outcome: out}, nil, now) != 0 {
			t.Fatal(out)
		}
	}
	for i, want := range []int{5, 10, 20, 40, 80, 160, 300, 300} {
		job.Retries = i
		if v := spaceRetry(job, domain.SpaceOutcome{}, context.DeadlineExceeded, now); v != time.Duration(want)*time.Second {
			t.Fatal(i, v)
		}
		sweep := domain.SpaceJob{Retries: i}
		if v := spaceRetry(sweep, domain.SpaceOutcome{}, context.DeadlineExceeded, now); (v == 0) != (i >= 5) {
			t.Fatal(i, v)
		}
	}
	if spaceRetry(domain.SpaceJob{Expires: now.Add(time.Second).UnixMilli()}, domain.SpaceOutcome{}, context.Canceled, now) != 0 {
		t.Fatal("expired sweep")
	}
}

type leaseBroker struct {
	SpaceBroker
	lost    error
	renewed chan struct{}
	retry   time.Duration
	acks    int
}

func (b *leaseBroker) Renew(context.Context, domain.SpaceJob) error {
	select {
	case <-b.renewed:
	default:
		close(b.renewed)
	}
	return b.lost
}
func (b *leaseBroker) Settle(_ context.Context, _ domain.SpaceJob, d time.Duration) error {
	b.acks++
	b.retry = d
	return nil
}

type testExecutor func(context.Context, string, *domain.SpaceDelivery) (domain.SpaceOutcome, error)

func (e testExecutor) Execute(ctx context.Context, op string, d *domain.SpaceDelivery) (domain.SpaceOutcome, error) {
	return e(ctx, op, d)
}

func TestSpaceWorkerLease(t *testing.T) {
	for _, mode := range []string{"lost", "timeout", "completed"} {
		b := &leaseBroker{renewed: make(chan struct{})}
		if mode == "lost" {
			b.lost = errors.New("lost")
		}
		w := SpaceWorker{Jobs: b, Timeout: time.Second, Heartbeat: time.Millisecond, Logger: slog.Default()}
		if mode == "timeout" {
			w.Timeout = 15 * time.Millisecond
		}
		j := domain.SpaceJob{Operation: "delivery", Delivery: &domain.SpaceDelivery{Attempts: 90}, Retries: 2}
		err := w.execute(t.Context(), j, testExecutor(func(ctx context.Context, op string, d *domain.SpaceDelivery) (domain.SpaceOutcome, error) {
			if op != "delivery" || d.Attempts != 3 {
				t.Error(op, d)
			}
			if mode == "completed" {
				select {
				case <-b.renewed:
					return domain.SpaceOutcome{Outcome: "completed"}, nil
				case <-ctx.Done():
					t.Error("no renewal")
				}
			}
			<-ctx.Done()
			return domain.SpaceOutcome{}, ctx.Err()
		}))
		if j.Delivery.Attempts != 90 {
			t.Fatal("mutated original locator")
		}
		switch mode {
		case "lost":
			if !errors.Is(err, b.lost) || b.acks != 0 {
				t.Fatal(mode, err, b.acks)
			}
		case "timeout":
			if err != nil || b.acks != 1 || b.retry != 20*time.Second {
				t.Fatal(mode, err, b.acks, b.retry)
			}
		case "completed":
			if err != nil || b.acks != 1 || b.retry != 0 {
				t.Fatal(mode, err, b.acks, b.retry)
			}
		}
	}
}
