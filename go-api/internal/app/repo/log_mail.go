package repo

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// A reservation is owned by one enqueue operation. Replaying that operation
// after a lost reply must return the same deadline. Other callers see queued.
var exportMailChange = redis.NewScript(`
local op=ARGV[1]
local token='queued:'..ARGV[3]
local value=redis.call('GET',KEYS[2]) or 'off'
if op=='restore' then
 if value==token then redis.call('SET',KEYS[2],'waiting','KEEPTTL') end
 return {'off'}
end
local raw=redis.call('GET',KEYS[1])
if not raw then return {} end
local t=cjson.decode(raw)
if t.requested_by~=ARGV[2] then return {} end
if t.status=='failed' or t.status=='canceled' then return {'off'} end
if value==token and (op=='enable' or op=='queue') then return {'queued',t.expires_at} end
if value~='waiting' and value~='off' then return {'queued'} end
if op=='get' then return {value} end
if op=='disable' then redis.call('DEL',KEYS[2]);return {'off'} end
if op=='queue' and value=='off' then return {'off'} end
local ttl=redis.call('PTTL',KEYS[1])
if t.status=='ready' then
 if ttl<=0 then return {} end
 redis.call('SET',KEYS[2],token,'PX',ttl)
 return {'queued',t.expires_at}
end
if ttl==-1 then redis.call('SET',KEYS[2],'waiting')
elseif ttl>0 then redis.call('SET',KEYS[2],'waiting','PX',ttl)
else return {} end
return {'waiting'}`)

func (s *Store) ChangeExportMail(ctx context.Context, t domain.ExportTask, op, token string) (string, *time.Time, error) {
	switch op {
	case "get", "disable":
	case "enable", "queue", "restore":
		if token == "" {
			return "", nil, domain.ErrExportScope
		}
	default:
		return "", nil, domain.ErrExportScope
	}
	key := s.cacheKey(exportKey(t.Tenant, t.Kind, t.Target, t.ID))
	reply, err := exportMailChange.Run(ctx, s.Cache, []string{key, key + ":email"}, op, t.Account, token).StringSlice()
	if err != nil {
		return "", nil, domain.ErrExportUnavailable
	}
	if len(reply) == 0 {
		if op == "queue" || op == "get" {
			return "off", nil, nil
		}
		return "", nil, domain.ErrExportMissing
	}
	if len(reply) == 1 {
		return reply[0], nil, nil
	}
	deadline := parseExportTime(reply[1])
	if deadline == nil {
		return "", nil, domain.ErrExportMissing
	}
	return reply[0], deadline, nil
}
