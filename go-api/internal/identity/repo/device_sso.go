package repo

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// Match the existing device login across rolling upgrades. Assertion IDs
// are consumed once. An approval retry may reuse its own reservation.
const deviceNonceTTL = 10 * time.Minute

func (s *Sessions) ConsumeDeviceAssertion(ctx context.Context, nonce string) (bool, error) {
	if nonce == "" {
		return false, nil
	}
	return s.client.SetNX(ctx, s.prefix+"sso_assertion_nonce:"+nonce, "1", deviceNonceTTL).Result()
}

var reserveDeviceNonce = redis.NewScript(`
local current=redis.call('GET', KEYS[1])
if current==ARGV[1] then return 1 end
if current then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
`)

func (s *Sessions) ReserveDeviceApproval(ctx context.Context, nonce, owner string) (bool, error) {
	if nonce == "" || owner == "" {
		return false, nil
	}
	n, err := reserveDeviceNonce.Run(ctx, s.client, []string{s.prefix + "device_approval_grant_nonce:" + nonce}, owner, int(deviceNonceTTL/time.Second)).Int()
	return n == 1, err
}

func (s *Sessions) ReleaseDeviceNonce(ctx context.Context, nonce, owner string) error {
	if nonce == "" || owner == "" {
		return nil
	}
	return releaseOwnedKey.Run(ctx, s.client, []string{s.prefix + "device_approval_grant_nonce:" + nonce}, owner).Err()
}
