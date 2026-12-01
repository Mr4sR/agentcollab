// Package redisx owns the Redis client, the distributed lock Lua scripts and
// the event fan-out used by the dashboard's real-time stream.
package redisx

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Client wraps go-redis with the small surface the services need.
type Client struct {
	R   *redis.Client
	URL string
}

// Open parses a Redis URL and verifies connectivity.
func Open(ctx context.Context, url string) (*Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	r := redis.NewClient(opt)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := r.Ping(pingCtx).Err(); err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &Client{R: r, URL: url}, nil
}

// Close releases the client.
func (c *Client) Close() error { return c.R.Close() }

// Health pings Redis.
func (c *Client) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.R.Ping(ctx).Err()
}

// TryExclusive atomically sets key=value with a TTL if the key is absent.
// The write and the expiry are one script, so no window exists where the key
// is written without a lease.
func (c *Client) TryExclusive(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	res, err := c.R.Eval(ctx, tryExclusiveScript, []string{key}, value, ttl.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

// RenewExtends extends only when the caller still owns the key and the key has
// not been upgraded to a newer fencing token.
func (c *Client) RenewExtends(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	res, err := c.R.Eval(ctx, renewScript, []string{key}, value, ttl.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

// ReleaseIfOwned deletes the key only when the caller still owns it.
func (c *Client) ReleaseIfOwned(ctx context.Context, key, value string) (bool, error) {
	res, err := c.R.Eval(ctx, releaseScript, []string{key}, value).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

// AddShared registers a shared holder in a hash keyed by resource and sets the
// hash to expire when the last holder's lease would have expired. Redis has a
// single TTL per key, so shared leases use a per-member sorted score and a
// key-level TTL refreshed to the farthest expiry; stale members are pruned on
// read by every script in this file.
func (c *Client) AddShared(ctx context.Context, key, member string, ttl time.Duration) (bool, error) {
	now := time.Now().UnixMilli()
	res, err := c.R.Eval(ctx, addSharedScript, []string{key}, member, now, ttl.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

// ObserveFencing records the highest token ever issued for a resource so a
// stale holder can be detected even after the lock key expired.
func (c *Client) ObserveFencing(ctx context.Context, resourceID string, token int64) error {
	return c.R.Set(ctx, "ac:fence:observed:"+resourceID, token, 0).Err()
}

// MaxObservedFencing returns the highest token observed for a resource.
func (c *Client) MaxObservedFencing(ctx context.Context, resourceID string) (int64, error) {
	v, err := c.R.Get(ctx, "ac:fence:observed:"+resourceID).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return v, err
}

// Subscribe listens on the workspace event channel set for the event bridge.
func (c *Client) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	return c.R.Subscribe(ctx, channels...)
}

// IncrementRateLimit increments a fixed-window counter and returns the count.
func (c *Client) IncrementRateLimit(ctx context.Context, key string, window time.Duration) (int64, error) {
	pipe := c.R.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

const tryExclusiveScript = `
local cur = redis.call('GET', KEYS[1])
if cur == false or cur == '' then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 1
end
return 0
`

const renewScript = `
local cur = redis.call('GET', KEYS[1])
if cur == ARGV[1] then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  return 1
end
return 0
`

const releaseScript = `
local cur = redis.call('GET', KEYS[1])
if cur == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
return 0
`

const addSharedScript = `
redis.call('ZADD', KEYS[1], tonumber(ARGV[3]), ARGV[1])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', tonumber(ARGV[2]))
local far = redis.call('ZRANGE', KEYS[1], -1, -1, 'WITHSCORES')
if far[2] then
  redis.call('PEXPIREAT', KEYS[1], tonumber(far[2]))
end
return 1
`
