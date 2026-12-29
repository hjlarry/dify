package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type OpenJobs struct {
	Cache  *redis.Client
	Prefix string
	TTL    time.Duration
}

type StoredJob struct {
	domain.OpenJob
	record string
}

func (s OpenJobs) key(tenant, id string) string {
	k := "run_job:" + tenant + ":" + id
	if s.Prefix != "" {
		return s.Prefix + ":" + k
	}
	return k
}

var claimOpenJob = redis.NewScript(`
if redis.call("HSETNX",KEYS[1],"record",ARGV[1])==0 then return 0 end
redis.call("EXPIRE",KEYS[1],ARGV[2])
return 1`)

// Claim atomically saves the proposed run ID with a finite lifetime. If a
// concurrent start won, use its record, never the loser's fresh run ID.
func (s OpenJobs) Claim(ctx context.Context, p run.Principal, job domain.OpenJob) (StoredJob, bool, error) {
	if s.Cache == nil || s.TTL < time.Second || !p.Valid() || job.Owner != domain.OwnerOf(p) || uuid.Validate(job.ID) != nil || uuid.Validate(job.Run) != nil {
		return StoredJob{}, false, domain.ErrInvalid
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return StoredJob{}, false, err
	}
	n, err := claimOpenJob.Run(ctx, s.Cache, []string{s.key(p.Tenant, job.ID)}, raw, int64(s.TTL/time.Second)).Int()
	if err != nil {
		return StoredJob{}, false, err
	}
	if n == 0 {
		existing, err := s.Get(ctx, p, job.ID)
		return existing, false, err
	}
	return StoredJob{OpenJob: job, record: string(raw)}, true, nil
}

func (s OpenJobs) Get(ctx context.Context, p run.Principal, id string) (StoredJob, error) {
	if !p.Valid() || uuid.Validate(id) != nil {
		return StoredJob{}, domain.ErrOpenJob
	}
	if s.Cache == nil {
		return StoredJob{}, domain.ErrInvalid
	}
	fields, err := s.Cache.HGetAll(ctx, s.key(p.Tenant, id)).Result()
	if err != nil {
		return StoredJob{}, err
	}
	j := StoredJob{record: fields["record"]}
	if j.record == "" || json.Unmarshal([]byte(j.record), &j.OpenJob) != nil || j.ID != id || j.Owner != domain.OwnerOf(p) || uuid.Validate(j.Run) != nil {
		return StoredJob{}, domain.ErrOpenJob
	}
	if _, err = j.StartTime(); err != nil {
		return StoredJob{}, domain.ErrOpenJob
	}
	for key, target := range map[string]any{"task_id": &j.Task, "conversation_id": &j.Conversation, "message_id": &j.Message, "stop_requested": &j.Stop, "ending": &j.Ending} {
		if v, ok := fields[key]; ok && json.Unmarshal([]byte(v), target) != nil {
			return StoredJob{}, domain.ErrOpenJob
		}
	}
	return j, nil
}

// Compare the immutable record so a delayed writer cannot change or erase
// a new generation of the same idempotency key after expiry.
var changeOpenJob = redis.NewScript(`
if redis.call("HGET",KEYS[1],"record") ~= ARGV[1] then return 0 end
if ARGV[2]=="discard" then return redis.call("DEL",KEYS[1]) end
if ARGV[2]=="keep" then
 local ttl=redis.call("TTL",KEYS[1])
 if ttl>=0 and ttl<tonumber(ARGV[3]) then redis.call("EXPIRE",KEYS[1],ARGV[3]) end
 return 1
end
if ARGV[2]=="ending" then
 if redis.call("HSETNX",KEYS[1],"ending",ARGV[4])==0 then return 2 end
else
 redis.call("HSET",KEYS[1],unpack(ARGV,4))
end
redis.call("EXPIRE",KEYS[1],ARGV[3])
return 1`)

func (s OpenJobs) change(ctx context.Context, j StoredJob, action string, ttl time.Duration, fields ...any) (bool, error) {
	if j.record == "" || s.Cache == nil || ttl < time.Second {
		return false, domain.ErrInvalid
	}
	args := []any{j.record, action, int64(ttl / time.Second)}
	n, err := changeOpenJob.Run(ctx, s.Cache, []string{s.key(j.Owner.Tenant, j.ID)}, append(args, fields...)...).Int()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, domain.ErrOpenJob
	}
	return n == 1, nil
}
func (s OpenJobs) Discard(ctx context.Context, j StoredJob) error {
	_, err := s.change(ctx, j, "discard", s.TTL)
	if errors.Is(err, domain.ErrOpenJob) {
		return nil
	}
	return err
}
func (s OpenJobs) Attach(ctx context.Context, j StoredJob, task, message, conversation string) error {
	var args []any
	for k, v := range map[string]string{"task_id": task, "message_id": message, "conversation_id": conversation} {
		if v != "" {
			b, _ := json.Marshal(v)
			args = append(args, k, b)
		}
	}
	if len(args) == 0 {
		return nil
	}
	_, err := s.change(ctx, j, "attach", s.TTL, args...)
	return err
}
func (s OpenJobs) RequestStop(ctx context.Context, j StoredJob) error {
	_, err := s.change(ctx, j, "stop", s.TTL, "stop_requested", "true")
	return err
}
func (s OpenJobs) Keep(ctx context.Context, j StoredJob, life time.Duration) error {
	_, err := s.change(ctx, j, "keep", life)
	return err
}
func (s OpenJobs) Settle(ctx context.Context, j StoredJob, end domain.JobEnding) (bool, error) {
	b, err := json.Marshal(end)
	if err != nil {
		return false, err
	}
	return s.change(ctx, j, "ending", s.TTL, b)
}
