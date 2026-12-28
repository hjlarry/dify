package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Launcher lets the API start newly scheduled runs immediately. Work beyond
// local capacity stays in PostgreSQL for a worker. The same lease algorithm
// covers both processes, independent of the requesting client's lifetime.
type Launcher struct {
	worker Worker
	slots  chan struct{}
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
}

func NewLauncher(w Worker, n int) *Launcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Launcher{worker: w, ctx: ctx, cancel: cancel, slots: make(chan struct{}, max(n, 1))}
}

func (l *Launcher) Start(id string) {
	if l == nil || id == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	select {
	case l.slots <- struct{}{}:
		l.active.Go(func() {
			defer func() { <-l.slots }()
			_, err := l.worker.RunOnce(l.ctx, id)
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, domain.ErrLease) {
				slog.Warn("workflow dispatch interrupted", "run_id", id)
			}
		})
	default:
	}
}

func (l *Launcher) Close(drain time.Duration) {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	timer := time.AfterFunc(drain, l.cancel)
	l.active.Wait()
	timer.Stop()
	l.cancel()
}
