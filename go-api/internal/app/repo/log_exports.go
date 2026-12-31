package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ExportTarget(ctx context.Context, scope domain.Scope, kind, target string) (domain.ExportTarget, error) {
	row, err := sqlc.New(s.Pool).ExportTarget(ctx, sqlc.ExportTargetParams{Tenant: scope.Tenant, Target: target, Kind: kind})
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.ErrMissing
	}
	return domain.ExportTarget{App: row.ID, Name: row.Name, Mode: row.Mode, MailName: row.MailName}, err
}

const exportPageSize = 20
const exportRetention = 7 * 24 * time.Hour

// The index stores logical task keys. Only Redis command keys carry the
// deployment prefix. Tenant hash tags keep multi-key operations in one slot.
func (s *Store) resultIndex(sc domain.Scope) string {
	return s.cacheKey("log_export_results:{" + sc.Tenant + "}:" + sc.Account)
}

func exportKey(tenant, kind, target, id string) string {
	return kind + "_log_export:{" + tenant + "}:" + target + ":" + id
}

func exportKind(sc domain.Scope, key string) string {
	if len(key) > 160 {
		return ""
	}
	parts := strings.Split(key, ":")
	if len(parts) != 4 || uuid.Validate(parts[2]) != nil || uuid.Validate(parts[3]) != nil {
		return ""
	}
	kind := strings.TrimSuffix(parts[0], "_log_export")
	if kind != "agent" && kind != "conversation" && kind != "workflow" || key != exportKey(sc.Tenant, kind, parts[2], parts[3]) {
		return ""
	}
	return kind
}

// A task may finish or be dismissed between MGET and repair. Compare the
// observed value and only update an existing active member.
var repairResult = redis.NewScript(`
if (redis.call("GET",KEYS[2]) or "")~=ARGV[2] then return 0 end
local removed=0
if ARGV[3]=="" then
 removed=redis.call("ZREM",KEYS[1],ARGV[1])
elseif redis.call("ZSCORE",KEYS[1],ARGV[1])=="inf" then
 redis.call("ZADD",KEYS[1],"XX",ARGV[3],ARGV[1])
end
local top=redis.call("ZREVRANGE",KEYS[1],0,0,"WITHSCORES")
if #top>0 and top[2]~="inf" then redis.call("PEXPIREAT",KEYS[1],tonumber(top[2])+tonumber(ARGV[4])) end
return removed`)

var readResultPage = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE",KEYS[1],"-inf",ARGV[1])
local active=redis.call("ZCOUNT",KEYS[1],"+inf","+inf")
local start=active+tonumber(ARGV[2])
local page=redis.call("ZREVRANGE",KEYS[1],start,start+tonumber(ARGV[3]))
table.insert(page,1,tostring(active))
return page`)

func parseExportTime(v string) *time.Time {
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05", v)
	}
	if err != nil {
		return nil
	}
	return &t
}

type resultTask struct {
	Tenant  string `json:"tenant_id"`
	Target  string `json:"app_id"`
	ID      string `json:"task_id"`
	Account string `json:"requested_by"`
	Status  string `json:"status"`
	Storage string `json:"storage_key"`
	Expires string `json:"expires_at"`
	Filters struct {
		Start  string `json:"start"`
		End    string `json:"end"`
		After  string `json:"created_at_after"`
		Before string `json:"created_at_before"`
	} `json:"filters"`
}

func exportResult(sc domain.Scope, kind, key, raw string, now time.Time) (*domain.ExportResult, bool) {
	var task resultTask
	if json.Unmarshal([]byte(raw), &task) != nil || task.Tenant != sc.Tenant || task.Account != sc.Account ||
		key != exportKey(sc.Tenant, kind, task.Target, task.ID) {
		return nil, false
	}
	if task.Status == "pending" || task.Status == "processing" {
		return nil, true
	}
	expiry := parseExportTime(task.Expires)
	if expiry == nil || !expiry.After(now) {
		return nil, false
	}
	if task.Status == "ready" {
		if task.Storage == "" || expiry.Sub(now) < time.Second {
			return nil, false
		}
	} else if task.Status != "failed" {
		return nil, false
	}
	start, end := task.Filters.Start, task.Filters.End
	if kind == "workflow" {
		start, end = task.Filters.After, task.Filters.Before
	}
	return &domain.ExportResult{Kind: kind, Target: task.Target, Task: task.ID, Status: task.Status, Expires: *expiry, Start: parseExportTime(start), End: parseExportTime(end)}, false
}

func (s *Store) resolveResults(ctx context.Context, sc domain.Scope, members []string, active bool) ([]domain.ExportResult, int, error) {
	out := []domain.ExportResult{}
	if len(members) == 0 {
		return out, 0, nil
	}
	index := s.resultIndex(sc)
	keys := make([]string, 0, len(members))
	for _, m := range members {
		if exportKind(sc, m) != "" {
			keys = append(keys, s.cacheKey(m))
		}
	}
	var records []any
	var err error
	if len(keys) > 0 {
		if records, err = s.Cache.MGet(ctx, keys...).Result(); err != nil {
			return nil, 0, err
		}
	}
	now := time.Now()
	removed := 0
	for _, key := range members {
		kind := exportKind(sc, key)
		if kind == "" {
			n, err := s.Cache.ZRem(ctx, index, key).Result()
			if err != nil {
				return nil, 0, err
			}
			removed += int(n)
			continue
		}
		raw, _ := records[0].(string)
		records = records[1:]
		result, running := exportResult(sc, kind, key, raw, now)
		if running {
			continue
		}
		score := ""
		if result != nil {
			if !active {
				out = append(out, *result)
				continue
			}
			ttl := exportRetention
			if result.Status == "failed" {
				ttl = 24 * time.Hour
			}
			score = strconv.FormatInt(result.Expires.Add(-ttl).UnixMilli(), 10)
		}
		n, err := repairResult.Run(ctx, s.Cache, []string{index, s.cacheKey(key)}, key, raw, score, exportRetention.Milliseconds()).Int()
		if err != nil {
			return nil, 0, err
		}
		removed += n
	}
	return out, removed, nil
}

func (s *Store) ListExportResults(ctx context.Context, sc domain.Scope, offset int) (domain.ExportPage, error) {
	var page domain.ExportPage
	if s.Cache == nil {
		return page, domain.ErrExportUnavailable
	}
	index := s.resultIndex(sc)
	if offset == 0 {
		members, err := s.Cache.ZRangeByScore(ctx, index, &redis.ZRangeBy{Min: "+inf", Max: "+inf", Count: exportPageSize}).Result()
		if err != nil {
			return page, err
		}
		if _, _, err = s.resolveResults(ctx, sc, members, true); err != nil {
			return page, err
		}
	}
	members, err := readResultPage.Run(ctx, s.Cache, []string{index}, time.Now().Add(-exportRetention).UnixMilli(), offset, exportPageSize).StringSlice()
	if err != nil || len(members) == 0 {
		return page, domain.ErrExportUnavailable
	}
	page.Active = members[0] != "0"
	members = members[1:]
	results, removed, err := s.resolveResults(ctx, sc, members[:min(len(members), exportPageSize)], false)
	if err != nil {
		return page, err
	}
	page.Results = results
	if len(members) > exportPageSize {
		next := offset + exportPageSize - removed
		page.Next = &next
	}
	return page, nil
}

func (s *Store) DismissExport(ctx context.Context, sc domain.Scope, kind, target, id string) error {
	key := exportKey(sc.Tenant, kind, target, id)
	if s.Cache == nil || exportKind(sc, key) == "" {
		return domain.ErrExportUnavailable
	}
	raw, err := s.Cache.Get(ctx, s.cacheKey(key)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	if raw != "" {
		var task resultTask
		if json.Unmarshal([]byte(raw), &task) != nil || task.Account != sc.Account || task.Status != "ready" && task.Status != "failed" {
			return nil
		}
	}
	return repairResult.Run(ctx, s.Cache, []string{s.resultIndex(sc), s.cacheKey(key)}, key, raw, "", exportRetention.Milliseconds()).Err()
}

// OperatorLogTarget is for local commands. HTTP callers must resolve
// their target through normal workspace authorization.
func (s *Store) OperatorLogTarget(ctx context.Context, id string, agent bool) (domain.ExportTask, error) {
	rows, err := sqlc.New(s.Pool).OperatorLogTargets(ctx, sqlc.OperatorLogTargetsParams{Target: id, Agent: agent})
	if err != nil {
		return domain.ExportTask{}, err
	}
	if len(rows) != 1 {
		return domain.ExportTask{}, domain.ErrMissing
	}
	r := rows[0]
	return domain.ExportTask{Kind: r.Kind, Target: r.Target, Tenant: r.Tenant}, nil
}
