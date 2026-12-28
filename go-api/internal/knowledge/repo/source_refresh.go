package repo

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

// RefreshSource uses the same lock as the Python credential gateway.
// Re-read both visibility and the current ciphertext after a competing
// refresh. The lease never holds a database transaction across plugin I/O.
func (s *Store) RefreshSource(ctx context.Context, a domain.Scope, p domain.SourceProvider, id string, stored bool, refresh domain.RefreshSourceFunc) (domain.SourceCredential, error) {
	var empty domain.SourceCredential
	load := func() (domain.SourceCredential, error) {
		r, err := s.SourceCredential(ctx, a, p, id, stored)
		if err == nil && (r.ID != id || r.AuthType != "oauth2") {
			return empty, domain.ErrSourceCredential
		}
		return r, err
	}
	key := s.cacheKey("oauth:credential-refresh:datasource:" + a.Tenant + ":" + id)
	var lock *db.Lease
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		var err error
		lock, err = db.TryLease(ctx, s.Cache, key, time.Minute)
		if err != nil {
			return empty, err
		}
		if lock != nil {
			break
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-timer.C:
			return empty, domain.ErrSourceUnavailable
		case <-time.After(100 * time.Millisecond):
		}
		if r, err := load(); err != nil || !r.NeedsRefresh() {
			return r, err
		}
	}
	defer lock.Release()
	current, err := load()
	if err != nil || !current.NeedsRefresh() {
		return current, err
	}
	if !lock.Renew() {
		return empty, domain.ErrSourceChanged
	}
	sealed, expires, err := refresh(lock.Context, current)
	if err != nil {
		return empty, err
	}
	if !lock.Renew() {
		return empty, domain.ErrSourceChanged
	}
	edit := domain.SourceEdit{Action: "refresh", Stored: stored, Expected: &current, Credential: domain.SourceCredential{ID: id, Sealed: sealed, Expires: expires}}
	// Refresh can be triggered from an individual dataset, but only acts on
	// the already resolved credential, scoped to the initiating actor.
	err = s.EditSource(lock.Context, domain.Scope{Tenant: a.Tenant, Account: a.Account}, p, edit)
	if err != nil && !errors.Is(err, domain.ErrSourceChanged) {
		return empty, err
	}
	latest, readErr := load()
	if readErr != nil {
		return empty, readErr
	}
	if err != nil && latest.NeedsRefresh() {
		return empty, err
	}
	return latest, nil
}
