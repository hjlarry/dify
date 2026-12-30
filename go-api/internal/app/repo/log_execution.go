package repo

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const exportLeaseSeconds = 120

func (s *Store) ExportTenants(ctx context.Context, cursor uint64) ([]string, uint64, error) {
	page, next, err := s.Cache.ZScan(ctx, s.cacheKey(queueRegistry), cursor, "", 500).Result()
	if err != nil {
		return nil, 0, domain.ErrExportUnavailable
	}
	tenants := make([]string, 0, len(page)/2)
	for i := 0; i+1 < len(page); i += 2 {
		if uuid.Validate(page[i]) == nil {
			tenants = append(tenants, page[i])
		}
	}
	return tenants, next, nil
}

var pruneExportTenant = redis.NewScript(`
local score=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
local clock=redis.call('TIME')
if score==tonumber(ARGV[2]) and tonumber(clock[1])*1000-score>=60000 then
 return redis.call('ZREM',KEYS[1],ARGV[1])
end
return 0`)

func (s *Store) pruneExports(ctx context.Context, tenant string) error {
	registry := s.cacheKey(queueRegistry)
	score, err := s.Cache.ZScore(ctx, registry, tenant).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return err
	}
	n, err := s.Cache.LLen(ctx, s.exportQueue(tenant)).Result()
	if err != nil || n != 0 {
		return err
	}
	return pruneExportTenant.Run(ctx, s.Cache, []string{registry}, tenant, int64(score)).Err()
}

// All changes to a task and its tenant-local indexes share one Redis slot.
// Reclaim abandons exactly one attempt, so a late writer cannot publish
// its file or remove its replacement's lease.
var transitionExport = redis.NewScript(`
local raw=redis.call('GET',KEYS[1])
local op=ARGV[1]
local entry=ARGV[2]..':'..ARGV[3]
local active=ARGV[4]..':'..ARGV[3]
local function expire_results()
 local last=redis.call('ZREVRANGE',KEYS[7],0,0,'WITHSCORES')
 if #last>0 and last[2]~='inf' then
  redis.call('PEXPIREAT',KEYS[7],tonumber(last[2])+tonumber(ARGV[11]))
 end
end
if op=='discard' then
 if (raw or '')~=ARGV[5] or redis.call('LINDEX',KEYS[4],0)~=entry then return 0 end
 redis.call('LPOP',KEYS[4])
 redis.call('ZREM',KEYS[3],active)
 redis.call('ZREM',KEYS[7],ARGV[2])
 expire_results()
 return 1
end
if not raw then return 0 end
local t=cjson.decode(raw)
if t.requested_by~=ARGV[3] or t.app_id~=ARGV[4] or t.task_id~=ARGV[12] then return 0 end
if op=='canceled' and t.status=='canceled' then return 2 end
if t.status~=ARGV[6] or (t.attempt or 0)~=tonumber(ARGV[7]) then return 0 end
local owner=redis.call('GET',KEYS[2])
if op=='claim' then
 if redis.call('LINDEX',KEYS[4],0)~=entry or owner then return 0 end
 local now=redis.call('TIME')
 redis.call('ZREMRANGEBYSCORE',KEYS[3],'-inf',tonumber(now[1])*1000+math.floor(tonumber(now[2])/1000))
 if redis.call('ZCARD',KEYS[3])>redis.call('LLEN',KEYS[4]) then return 0 end
 if ARGV[9]=='' then
  redis.call('SET',KEYS[2],ARGV[8],'EX',ARGV[13])
  redis.call('SET',KEYS[1],ARGV[5],'KEEPTTL')
  return 1
 end
elseif op=='canceled' then
 if t.status~='pending' then return 0 end
elseif t.status~='processing' or owner~=ARGV[8] then
 return 0
end
redis.call('SET',KEYS[1],ARGV[5])
redis.call('PEXPIREAT',KEYS[1],ARGV[9])
if redis.call('GET',KEYS[5])==t.task_id then redis.call('PEXPIREAT',KEYS[5],ARGV[9]) end
if op=='ready' then redis.call('PEXPIREAT',KEYS[6],ARGV[9]) else redis.call('DEL',KEYS[6]) end
redis.call('DEL',KEYS[2])
redis.call('ZREM',KEYS[3],active)
redis.call('LREM',KEYS[4],1,entry)
if op=='canceled' then
 redis.call('ZREM',KEYS[7],ARGV[2])
else
 redis.call('ZADD',KEYS[7],'XX',ARGV[10],ARGV[2])
end
expire_results()
return 1`)

func (s *Store) transitionExport(ctx context.Context, op string, prior, next domain.ExportTask, raw []byte, now time.Time) (int, error) {
	sc := domain.Scope{Tenant: prior.Tenant, Account: prior.Account}
	key := exportKey(prior.Tenant, prior.Kind, prior.Target, prior.ID)
	keys := []string{s.cacheKey(key), s.cacheKey(key + ":lease"), s.activeExports(sc.Tenant), s.exportQueue(sc.Tenant), s.latestExportKey(sc, prior.Kind, prior.Target), s.cacheKey(key + ":email"), s.resultIndex(sc)}
	token := prior.Token
	if op == "claim" {
		token = next.Token
	}
	expires := ""
	if next.Expires != nil && next.Status != "processing" {
		expires = strconv.FormatInt(next.Expires.UnixMilli(), 10)
	}
	if op != "discard" {
		data, err := marshalExport(next)
		if err != nil {
			return 0, err
		}
		raw = data
	}
	result, err := transitionExport.Run(ctx, s.Cache, keys, op, key, sc.Account, prior.Target, raw, prior.Status, prior.Attempt, token, expires, now.UnixMilli(), exportRetention.Milliseconds(), prior.ID, exportLeaseSeconds).Int()
	if err != nil {
		return 0, domain.ErrExportUnavailable
	}
	return result, nil
}

func (s *Store) ClaimExport(ctx context.Context, tenant string) (domain.ExportTask, error) {
	var empty domain.ExportTask
	entry, err := s.Cache.LIndex(ctx, s.exportQueue(tenant), 0).Result()
	if errors.Is(err, redis.Nil) {
		return empty, s.pruneExports(ctx, tenant)
	}
	if err != nil {
		return empty, domain.ErrExportUnavailable
	}
	parts := strings.Split(entry, ":")
	if len(parts) != 5 || uuid.Validate(parts[4]) != nil {
		return empty, domain.ErrExportScope
	}
	key := strings.Join(parts[:4], ":")
	kind := exportKind(domain.Scope{Tenant: tenant}, key)
	if kind == "" {
		return empty, domain.ErrExportScope
	}
	raw, err := s.Cache.Get(ctx, s.cacheKey(key)).Bytes()
	if err != nil && !errors.Is(err, redis.Nil) {
		return empty, domain.ErrExportUnavailable
	}
	now := time.Now().UTC()
	task, err := decodeExport(raw, kind, tenant, parts[2], parts[3], now)
	if err != nil || task.Account != parts[4] || task.Status != "pending" && task.Status != "processing" {
		stale := domain.ExportTask{Kind: kind, Tenant: tenant, Target: parts[2], ID: parts[3], Account: parts[4]}
		_, err = s.transitionExport(ctx, "discard", stale, empty, raw, now)
		return empty, err
	}
	claimed, err := task.Claim(strings.ReplaceAll(uuid.NewString(), "-", ""), now)
	if err != nil {
		return empty, err
	}
	ok, err := s.transitionExport(ctx, "claim", task, claimed, nil, now)
	if err != nil || ok != 1 || claimed.Status != "processing" {
		return empty, err
	}
	return claimed, nil
}

var renewExport = redis.NewScript(`
if redis.call('GET',KEYS[2])~=ARGV[1] then return 0 end
local raw=redis.call('GET',KEYS[1])
if not raw then return 0 end
local before=cjson.decode(raw).progress
local after=cjson.decode(ARGV[2]).progress
if not before or before==cjson.null or
 (before.stage~='uploading' and after.rows_written>=before.rows_written and
 (after.stage=='uploading' or after.rows_written>before.rows_written)) then
 redis.call('SET',KEYS[1],ARGV[2],'KEEPTTL')
end
return redis.call('EXPIRE',KEYS[2],ARGV[3])`)

func (s *Store) RenewExport(ctx context.Context, t domain.ExportTask, progress domain.ExportProgress) (bool, error) {
	if t.Token == "" || t.Status != "processing" {
		return false, nil
	}
	t.Progress = &progress
	raw, err := marshalExport(t)
	if err != nil {
		return false, err
	}
	key := s.cacheKey(exportKey(t.Tenant, t.Kind, t.Target, t.ID))
	ok, err := renewExport.Run(ctx, s.Cache, []string{key, key + ":lease"}, t.Token, raw, exportLeaseSeconds).Int()
	if err != nil {
		return false, domain.ErrExportUnavailable
	}
	return ok == 1, nil
}

func (s *Store) FinishExport(ctx context.Context, t domain.ExportTask, ready bool) (domain.ExportTask, error) {
	now := time.Now().UTC()
	final, err := t.Finish(ready, now)
	if err != nil {
		return domain.ExportTask{}, err
	}
	ok, err := s.transitionExport(ctx, final.Status, t, final, nil, now)
	if err != nil {
		return domain.ExportTask{}, err
	}
	if ok != 1 {
		return domain.ExportTask{}, domain.ErrExportLease
	}
	return final, nil
}

func (s *Store) CancelExport(ctx context.Context, t domain.ExportTask, account string) (domain.ExportTask, error) {
	now := time.Now().UTC()
	canceled, err := t.Cancel(account, now)
	if err != nil || t.Status == "canceled" {
		return canceled, err
	}
	ok, err := s.transitionExport(ctx, "canceled", t, canceled, nil, now)
	if err != nil {
		return domain.ExportTask{}, err
	}
	if ok == 2 {
		return s.GetExport(ctx, domain.Scope{Tenant: t.Tenant, Account: account}, t.Kind, t.Target, t.ID)
	}
	if ok != 1 {
		return domain.ExportTask{}, domain.ErrExportCancel
	}
	return canceled, nil
}
