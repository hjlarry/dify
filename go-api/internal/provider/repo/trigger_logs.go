package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Store) TriggerValidation(ctx context.Context, endpoint string) (*domain.TriggerValidation, error) {
	if uuid.Validate(endpoint) != nil {
		return nil, domain.ErrInvalid
	}
	raw, err := s.Cache.Get(ctx, s.triggerDraftKey(endpoint)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record struct {
		ID string `json:"id"`
		domain.TriggerValidation
	}
	if json.Unmarshal(raw, &record) != nil || record.ID != endpoint || record.Endpoint != endpoint || uuid.Validate(record.Tenant) != nil || record.Properties == nil {
		return nil, nil
	}
	return &record.TriggerValidation, nil
}

func (s *Store) triggerLogsKey(endpoint string) string {
	return s.key("trigger:subscription:builder:logs:" + endpoint)
}

func readTriggerLogs(ctx context.Context, client redis.Cmdable, key, endpoint string) ([]domain.TriggerLog, error) {
	raw, err := client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return []domain.TriggerLog{}, nil
	}
	if err != nil {
		return nil, err
	}
	var logs []domain.TriggerLog
	if json.Unmarshal(raw, &logs) != nil || logs == nil {
		return nil, domain.ErrInvalid
	}
	for _, entry := range logs {
		if entry.Endpoint != endpoint {
			return nil, domain.ErrInvalid
		}
	}
	return logs, nil
}

func (s *Store) TriggerLogs(ctx context.Context, sc domain.Scope, id domain.ID, key string) ([]domain.TriggerLog, error) {
	draft, err := s.TriggerDraft(ctx, sc, id, key)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return nil, domain.ErrSubscriptionNotFound
	}
	return readTriggerLogs(ctx, s.Cache, s.triggerLogsKey(key), key)
}

// Retain the existing JSON-array format while handling parallel verification
// callbacks without dropping entries. The builder expiry is never extended.
func (s *Store) AppendTriggerLog(ctx context.Context, entry domain.TriggerLog) error {
	if uuid.Validate(entry.Endpoint) != nil {
		return domain.ErrInvalid
	}
	key := s.triggerLogsKey(entry.Endpoint)
	for {
		err := s.Cache.Watch(ctx, func(tx *redis.Tx) error {
			logs, err := readTriggerLogs(ctx, tx, key, entry.Endpoint)
			if err != nil {
				return err
			}
			logs = append(logs, entry)
			data, err := json.Marshal(logs[max(0, len(logs)-10):])
			if err != nil {
				return err
			}
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error { pipe.Set(ctx, key, data, draftLifetime); return nil })
			return err
		}, key)
		if !errors.Is(err, redis.TxFailedErr) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
