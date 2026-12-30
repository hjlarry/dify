package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const queueRegistry = "log_export_queued_tenants"

func marshalExport(t domain.ExportTask) ([]byte, error) {
	return json.Marshal(struct {
		domain.ExportTask
		Filters domain.View `json:"filters"`
	}{t, t.Filters.Values(t.Kind, false)})
}

func decodeExport(data []byte, kind, tenant, target, id string, now time.Time) (domain.ExportTask, error) {
	var v struct {
		domain.ExportTask
		Filters *struct {
			Keyword    *string  `json:"keyword"`
			Status     *string  `json:"status"`
			Start      string   `json:"start"`
			End        string   `json:"end"`
			After      string   `json:"created_at_after"`
			Before     string   `json:"created_at_before"`
			Annotation string   `json:"annotation_status"`
			Sort       string   `json:"sort_by"`
			Sources    []string `json:"sources"`
			Users      []string `json:"end_user_ids"`
			Accounts   []string `json:"account_ids"`
		} `json:"filters"`
	}
	if json.Unmarshal(data, &v) != nil || v.Filters == nil || v.Tenant != tenant || v.Target != target || v.ID != id || uuid.Validate(v.Account) != nil || !v.Live(now) {
		return domain.ExportTask{}, domain.ErrExportMissing
	}
	t, f := v.ExportTask, v.Filters
	if kind == "workflow" {
		f.Start, f.End = f.After, f.Before
	}
	t.Kind = kind
	t.Filters = domain.ExportFilters{
		Keyword: f.Keyword, Status: f.Status, Start: parseExportTime(f.Start), End: parseExportTime(f.End),
		Annotation: f.Annotation, Sort: f.Sort, Sources: f.Sources, Users: f.Users, Accounts: f.Accounts,
	}
	if f.Start != "" && t.Filters.Start == nil || f.End != "" && t.Filters.End == nil {
		return domain.ExportTask{}, domain.ErrExportMissing
	}
	return t, nil
}

func (s *Store) latestExportKey(sc domain.Scope, kind, target string) string {
	return s.cacheKey(kind + "_log_export_latest:{" + sc.Tenant + "}:" + target + ":" + sc.Account)
}

func (s *Store) GetExport(ctx context.Context, sc domain.Scope, kind, target, id string) (domain.ExportTask, error) {
	var empty domain.ExportTask
	if s.Cache == nil {
		return empty, domain.ErrExportUnavailable
	}
	if uuid.Validate(id) != nil {
		return empty, domain.ErrExportMissing
	}
	raw, err := s.Cache.Get(ctx, s.cacheKey(exportKey(sc.Tenant, kind, target, id))).Bytes()
	if errors.Is(err, redis.Nil) {
		return empty, domain.ErrExportMissing
	}
	if err != nil {
		return empty, domain.ErrExportUnavailable
	}
	return decodeExport(raw, kind, sc.Tenant, target, id, time.Now())
}

func (s *Store) LatestExport(ctx context.Context, sc domain.Scope, kind, target string) (*domain.ExportTask, error) {
	if s.Cache == nil {
		return nil, domain.ErrExportUnavailable
	}
	id, err := s.Cache.Get(ctx, s.latestExportKey(sc, kind, target)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.ErrExportUnavailable
	}
	t, err := s.GetExport(ctx, sc, kind, target, id)
	if errors.Is(err, domain.ErrExportMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.Account != sc.Account {
		return nil, nil
	}
	return &t, nil
}

// The global registry and per-tenant queues occupy different cluster slots.
// Register first and keep a monotonic score so a concurrent prune cannot
// drop a newly active tenant while a task is being appended.
var recordExportTenant = redis.NewScript(`
local clk=redis.call('TIME')
local now=tonumber(clk[1])*1000+math.floor(tonumber(clk[2])/1000)
local last=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
return redis.call('ZADD',KEYS[1],math.max(now,last+1),ARGV[1])
`)

var enqueueExport = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==1 then return 1 end
local clk=redis.call('TIME')
local now=tonumber(clk[1])*1000+math.floor(tonumber(clk[2])/1000)
redis.call('ZREMRANGEBYSCORE',KEYS[3],'-inf',now)
if redis.call('ZSCORE',KEYS[3],ARGV[1]) then return 0 end
if ARGV[6]~='' then
 local original=redis.call('GET',KEYS[6])
 if not original then return -1 end
 local old=cjson.decode(original)
 if old.status~='failed' or old.requested_by~=ARGV[7] then return -1 end
 redis.call('ZREM',KEYS[5],ARGV[6])
end
redis.call('SET',KEYS[1],ARGV[2])
redis.call('SET',KEYS[2],ARGV[3])
redis.call('ZADD',KEYS[3],'+inf',ARGV[1])
redis.call('PERSIST',KEYS[3])
redis.call('ZREMRANGEBYSCORE',KEYS[5],'-inf',now-tonumber(ARGV[5]))
redis.call('ZADD',KEYS[5],'+inf',ARGV[4])
redis.call('PERSIST',KEYS[5])
redis.call('RPUSH',KEYS[4],ARGV[4]..':'..ARGV[7])
return 1
`)

func (s *Store) exportQueue(tenant string) string {
	return s.cacheKey("log_export_queue:{" + tenant + "}")
}
func (s *Store) activeExports(tenant string) string {
	return s.cacheKey("log_export_active:{" + tenant + "}")
}

func (s *Store) SaveExport(ctx context.Context, t domain.ExportTask, retryOf string) error {
	if s.Cache == nil {
		return domain.ErrExportUnavailable
	}
	sc := domain.Scope{Tenant: t.Tenant, Account: t.Account}
	key := exportKey(t.Tenant, t.Kind, t.Target, t.ID)
	if t.Status != "pending" || t.Attempt != 0 || exportKind(sc, key) == "" || uuid.Validate(t.Account) != nil || uuid.Validate(t.Tenant) != nil {
		return domain.ErrExportScope
	}
	raw, err := marshalExport(t)
	if err != nil {
		return err
	}
	orig, remove := key, ""
	if retryOf != "" {
		orig = exportKey(t.Tenant, t.Kind, t.Target, retryOf)
		if exportKind(sc, orig) == "" {
			return domain.ErrExportMissing
		}
		remove = orig
	}
	if err = recordExportTenant.Run(ctx, s.Cache, []string{s.cacheKey(queueRegistry)}, t.Tenant).Err(); err != nil {
		return domain.ErrExportUnavailable
	}
	keys := []string{s.cacheKey(key), s.latestExportKey(sc, t.Kind, t.Target), s.activeExports(t.Tenant), s.exportQueue(t.Tenant), s.resultIndex(sc), s.cacheKey(orig)}
	result, err := enqueueExport.Run(ctx, s.Cache, keys, t.Target+":"+t.Account, raw, t.ID, key, exportRetention.Milliseconds(), remove, t.Account).Int()
	if err != nil {
		return domain.ErrExportUnavailable
	}
	switch result {
	case -1:
		return domain.ErrExportMissing
	case 0:
		return domain.ErrExportBusy
	}
	return nil
}
