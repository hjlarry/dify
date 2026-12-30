package repo

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Sessions) deviceKey(code string) string   { return s.prefix + "device_code:" + code }
func (s *Sessions) userCodeKey(code string) string { return s.prefix + "user_code:" + code }

func deviceUserCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXY3456789"
	limit := big.NewInt(int64(len(alphabet)))
	var digits [9]byte
	for i := range digits {
		if i == 4 {
			digits[i] = '-'
			continue
		}
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		digits[i] = alphabet[n.Int64()]
	}
	return string(digits[:]), nil
}

func (s *Sessions) StartDevice(ctx context.Context, client, label, ip string) (domain.DeviceState, error) {
	var state domain.DeviceState
	var data [24]byte
	if _, err := rand.Read(data[:]); err != nil {
		return state, err
	}
	code := "dc_" + base64.RawURLEncoding.EncodeToString(data[:])
	for range 5 {
		userCode, err := deviceUserCode()
		if err != nil {
			return state, err
		}
		key := s.userCodeKey(userCode)
		ok, err := s.client.SetNX(ctx, key, code, domain.DeviceTTL).Result()
		if err != nil {
			return state, err
		}
		if !ok {
			continue
		}
		state = domain.DeviceState{Code: code, UserCode: userCode, Client: client, Label: label, IP: ip, Status: domain.DevicePending, Created: time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00")}
		b, err := json.Marshal(state)
		if err == nil {
			err = s.client.Set(ctx, s.deviceKey(code), b, domain.DeviceTTL).Err()
		}
		if err != nil {
			_ = releaseOwnedKey.Run(ctx, s.client, []string{key}, code).Err()
			return domain.DeviceState{}, err
		}
		return state, nil
	}
	return state, errors.New("could not allocate a unique device user code")
}

func (s *Sessions) LookupDevice(ctx context.Context, userCode string) (*domain.DeviceState, error) {
	userCode = strings.ToUpper(strings.TrimSpace(userCode))
	code, err := s.client.Get(ctx, s.userCodeKey(userCode)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	state, err := s.LoadDevice(ctx, code)
	if err != nil || state == nil || state.UserCode != userCode {
		return nil, err
	}
	return state, nil
}

func decodeDevice(code, raw string, err error) (*domain.DeviceState, error) {
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state domain.DeviceState
	if json.Unmarshal([]byte(raw), &state) != nil || state.UserCode == "" {
		return nil, nil
	}
	switch state.Status {
	case domain.DevicePending, domain.DeviceApproved, domain.DeviceDenied:
		state.Code = code
		return &state, nil
	}
	return nil, nil
}

func (s *Sessions) LoadDevice(ctx context.Context, code string) (*domain.DeviceState, error) {
	raw, err := s.client.Get(ctx, s.deviceKey(code)).Result()
	return decodeDevice(code, raw, err)
}

// Keep seconds since epoch compatible with the Python poll limiter. The
// read and reset share one script so simultaneous polls cannot both pass.
var recordDevicePoll = redis.NewScript(`
local previous=tonumber(redis.call("GET",KEYS[1]))
redis.call("SETEX",KEYS[1],ARGV[2],ARGV[1])
if previous and tonumber(ARGV[1])-previous < tonumber(ARGV[3]) then return 0 end
return 1
`)

func (s *Sessions) RecordDevicePoll(ctx context.Context, code string) (bool, error) {
	now := strconv.FormatFloat(float64(time.Now().UnixMicro())/1e6, 'f', 6, 64)
	n, err := recordDevicePoll.Run(ctx, s.client, []string{s.deviceKey(code) + ":last_poll"}, now, int(domain.DeviceTTL/time.Second), int(domain.DevicePollInterval/time.Second)).Int()
	return n == 1, err
}

// Terminal writes are idempotent only for the same transition. Append
// validated JSON verbatim so Redis cjson keeps empty workspaces as [].
var resolveDevice = redis.NewScript(`
local raw=redis.call("GET",KEYS[1])
if not raw then return 0 end
local ok,state=pcall(cjson.decode,raw)
if not ok or type(state)~="table" then return 0 end
if state.status~="pending" then
 if state.status==ARGV[1] and state.token_id==ARGV[2] then return 1 end
 return 0
end
state.status=ARGV[1]
state.token_id=ARGV[2]
state.poll_payload=nil
local nextState=cjson.encode(state)
if ARGV[1]=="approved" then
 nextState=string.sub(nextState,1,-2)..',"poll_payload":'..ARGV[3]..'}'
end
local ttl=math.max(redis.call("TTL",KEYS[1]),tonumber(ARGV[4]))
redis.call("SETEX",KEYS[1],ttl,nextState)
return 1
`)

func (s *Sessions) ResolveDevice(ctx context.Context, code, owner string, payload *domain.DevicePayload) error {
	status, tokenID, floor := domain.DeviceDenied, "", 1
	var data []byte
	if payload != nil {
		status, tokenID, floor = domain.DeviceApproved, payload.TokenID, 60
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	n, err := resolveDevice.Run(ctx, s.client, []string{s.deviceKey(code)}, status, domain.DeviceMarker(owner, tokenID), string(data), floor).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrDeviceStateLost
	}
	return nil
}

var consumeDevice = redis.NewScript(`
local raw=redis.call("GET",KEYS[1])
if not raw then return nil end
local ok,state=pcall(cjson.decode,raw)
if not ok or type(state)~="table" or state.status=="pending" then return nil end
redis.call("DEL",KEYS[1])
return raw
`)

func (s *Sessions) ConsumeDevice(ctx context.Context, code string) (*domain.DeviceState, error) {
	raw, err := consumeDevice.Run(ctx, s.client, []string{s.deviceKey(code)}).Text()
	state, err := decodeDevice(code, raw, err)
	if err == nil && state != nil {
		// The user code may have expired and been reallocated while approved.
		_ = releaseOwnedKey.Run(ctx, s.client, []string{s.userCodeKey(state.UserCode)}, code).Err()
	}
	return state, err
}
func (s *Sessions) ClaimDeviceApproval(ctx context.Context, guard, owner string, ttl time.Duration) (bool, error) {
	return s.client.SetNX(ctx, s.prefix+"oauth_device:approval_guard:"+guard, owner, ttl).Result()
}
func (s *Sessions) ReleaseDeviceApproval(ctx context.Context, guard, owner string) error {
	return releaseOwnedKey.Run(ctx, s.client, []string{s.prefix + "oauth_device:approval_guard:" + guard}, owner).Err()
}
