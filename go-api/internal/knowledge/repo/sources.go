package repo

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"time"
)

// Only previously authorized documents can use the stored read path. A
// missing explicit credential must never fall back to another integration.
func (s *Store) SourceCredential(ctx context.Context, a domain.Scope, p domain.SourceProvider, selected string, stored bool) (domain.SourceCredential, error) {
	if selected != "" && uuid.Validate(selected) != nil {
		return domain.SourceCredential{}, domain.ErrSourceCredential
	}
	r, err := sqlc.New(s.Pool).SourceCredential(ctx, sqlc.SourceCredentialParams{
		Tenant: a.Tenant, Plugin: p.Plugin, Provider: p.Name, Selected: selected, Actor: a.Account, Stored: stored})
	if errors.Is(err, pgx.ErrNoRows) {
		if selected == "" && p.DefaultURL != "" {
			return domain.SourceCredential{}, nil
		}
		return domain.SourceCredential{}, domain.ErrSourceCredential
	}
	return domain.SourceCredential{ID: r.ID, Owner: r.Owner, AuthType: r.AuthType, Sealed: r.Sealed, Expires: int64(r.ExpiresAt)}, err
}

func (s *Store) crawlKey(r domain.CrawlRef) string {
	if s.Prefix == "" {
		return r.TimerKey()
	}
	return s.Prefix + ":" + r.TimerKey()
}
func (s *Store) CrawlStarted(ctx context.Context, r domain.CrawlRef) float64 {
	if s.Cache == nil {
		return 0
	}
	n, _ := s.Cache.Get(ctx, s.crawlKey(r)).Float64()
	return n
}
func (s *Store) MarkCrawl(ctx context.Context, r domain.CrawlRef, t time.Time) {
	if s.Cache != nil {
		_ = s.Cache.Set(ctx, s.crawlKey(r), float64(t.UnixMicro())/1e6, 24*time.Hour).Err()
	}
}
