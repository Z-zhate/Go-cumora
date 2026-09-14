// Package infra provides the Redis primitives the agent runtime depends
// on, ported 1:1 from server/src/agents/seen-boundary.ts and the
// scheduler's claim/rate-limit semantics (GO_MIGRATION.md §4.3, §6).
//
// Safety: every key lives under the `cgpool:` namespace exactly as in
// the Node implementation; tests use a poc-test-* sub-namespace and
// clean up after themselves.
package infra

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Lua scripts, byte-identical semantics to seen-boundary.ts.

// monotonicSetScript: set key=ARGV[1] IFF ARGV[1] > current (or key
// absent), refreshing TTL on success. Race-free GET+SET; never regresses.
var monotonicSetScript = redis.NewScript(`
local cur = tonumber(redis.call('GET', KEYS[1])) or 0
local newv = tonumber(ARGV[1]) or 0
if newv > cur then
  redis.call('SET', KEYS[1], newv, 'EX', ARGV[2])
  return 1
end
return 0
`)

// consumeScript: atomic GET+DEL; returns the stored value or false.
var consumeScript = redis.NewScript(`
local v = redis.call('GET', KEYS[1])
if v then
  redis.call('DEL', KEYS[1])
  return v
end
return false
`)

// Limits, mirrored from seen-boundary.ts / scheduler.ts.
const (
	SeenTTL         = 600 * time.Second // cgpool:seen
	AnchorTTL       = 600 * time.Second // cgpool:compose-anchor
	HoldTTL         = 120 * time.Second // cgpool:held
	ClaimTTL        = 60 * time.Second  // scheduler claim
	TurnRateTTL     = 60 * time.Second  // agent-turn-rate budget window
	SteerRateTTL    = 60 * time.Second  // steer-rate window
	TurnRatePerMin  = 30                // AGENT_TURN_RATE_PER_MINUTE
	SteerRatePerMin = 30                // STEER_RATE_PER_MINUTE
)

// Redis wraps the client plus the shared Lua scripts.
type Redis struct {
	rdb *redis.Client
}

// New builds the client. Options carry Addr/Password/DB.
func New(opts *redis.Options) *Redis {
	return &Redis{rdb: redis.NewClient(opts)}
}

// Close releases the underlying client.
func (r *Redis) Close() error {
	return r.rdb.Close()
}

// Subscribe returns a pub/sub channel subscription (scheduler bus).
func (r *Redis) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	return r.rdb.Subscribe(ctx, channels...)
}

// Publish sends a message and returns the number of currently subscribed
// receivers, matching node-redis publish() and scheduler deliverWake's
// subscriber count. The count is used to decide whether a resting pod
// must be ensured.
func (r *Redis) Publish(ctx context.Context, channel, payload string) error {
	_, err := r.PublishCount(ctx, channel, payload)
	return err
}

func (r *Redis) PublishCount(ctx context.Context, channel, payload string) (int64, error) {
	return r.rdb.Publish(ctx, channel, payload).Result()
}

// --- sorted-set + hash primitives (wake-retry queue) ---------------------

func (r *Redis) ZAdd(ctx context.Context, key string, score float64, member string) error {
	return r.rdb.ZAdd(ctx, key, redis.Z{Score: score, Member: member}).Err()
}

// ZRangeByScore returns members with score in [min, max], ascending,
// limited to limit entries.
func (r *Redis) ZRangeByScore(ctx context.Context, key string, min, max float64, limit int) ([]string, error) {
	return r.rdb.ZRangeByScore(ctx, key, &redis.ZRangeBy{
		Min:   strconv.FormatFloat(min, 'f', -1, 64),
		Max:   strconv.FormatFloat(max, 'f', -1, 64),
		Count: int64(limit),
	}).Result()
}

// ZRem removes a member; returns 1 when it was present (the atomic
// claim primitive for the retry queue).
func (r *Redis) ZRem(ctx context.Context, key, member string) (int64, error) {
	return r.rdb.ZRem(ctx, key, member).Result()
}

// ZAddNX adds member with score only if absent (the thinking-claim's
// atomic acceptance gate — ZADD ... NX). Returns true when added.
func (r *Redis) ZAddNX(ctx context.Context, key string, score float64, member string) (bool, error) {
	added, err := r.rdb.ZAddNX(ctx, key, redis.Z{Score: score, Member: member}).Result()
	if err != nil {
		return false, err
	}
	return added == 1, nil
}

// ZRangeWithScores returns members with their scores (ascending by
// score); used by thinking/peek (ZRANGE 0 -1 WITHSCORES).
func (r *Redis) ZRangeWithScores(ctx context.Context, key string) ([]redis.Z, error) {
	return r.rdb.ZRangeWithScores(ctx, key, 0, -1).Result()
}

// HGetAll returns every field/value of a hash (worklog peek).
func (r *Redis) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	return r.rdb.HGetAll(ctx, key).Result()
}

// BLPop blocks up to timeout for a value on the first non-empty list;
// returns (key, value) or ("", nil) when the context is cancelled.
func (r *Redis) BLPop(ctx context.Context, key string, timeout time.Duration) (string, string, error) {
	res, err := r.rdb.BLPop(ctx, timeout, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) || errors.Is(err, context.Canceled) {
			return "", "", nil
		}
		return "", "", err
	}
	if len(res) != 2 {
		return "", "", nil
	}
	return res[0], res[1], nil
}

func (r *Redis) HSet(ctx context.Context, key, field, value string) error {
	return r.rdb.HSet(ctx, key, field, value).Err()
}

// HSetNX sets field=value only if absent; returns true when written
// (the worklog claim's atomic acceptance gate).
func (r *Redis) HSetNX(ctx context.Context, key, field, value string) (bool, error) {
	return r.rdb.HSetNX(ctx, key, field, value).Result()
}

func (r *Redis) HGet(ctx context.Context, key, field string) (string, error) {
	return r.rdb.HGet(ctx, key, field).Result()
}

func (r *Redis) HDel(ctx context.Context, key string, fields ...string) error {
	return r.rdb.HDel(ctx, key, fields...).Err()
}

func (r *Redis) Get(ctx context.Context, key string) (string, error) {
	return r.rdb.Get(ctx, key).Result()
}

// Set writes key=value with a TTL (overwrite semantics; the busy lease
// and compose-anchor paths use this).
func (r *Redis) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return r.rdb.Set(ctx, key, value, ttl).Err()
}

// SetNX writes key=value with TTL only if the key is unset (used by
// the in-proc worklog claim path).
func (r *Redis) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	return r.rdb.SetNX(ctx, key, value, ttl).Result()
}

// GetDel atomically reads then deletes the key (worklog re-acquire
// peek-then-keep pattern).
func (r *Redis) GetDel(ctx context.Context, key string) (string, error) {
	return r.rdb.GetDel(ctx, key).Result()
}

func (r *Redis) Incr(ctx context.Context, key string) (int64, error) {
	return r.rdb.Incr(ctx, key).Result()
}

func (r *Redis) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return r.rdb.Expire(ctx, key, ttl).Err()
}

func (r *Redis) Del(ctx context.Context, keys ...string) error {
	return r.rdb.Del(ctx, keys...).Err()
}

// --- seen cursor (cgpool:seen:<agent>:<convo>) ---------------------------

func seenKey(agentID, convoID string) string {
	return fmt.Sprintf("cgpool:seen:%s:%s", agentID, convoID)
}

// RecordSeen marks that the agent has been SHOWN messages up to seq.
// Monotonic: never regresses; refreshes TTL on advance. Fail-open: Redis
// errors are swallowed (caller is on a turn hot path) — mirroring
// recordSeen's fire-and-forget contract.
func (r *Redis) RecordSeen(ctx context.Context, agentID, convoID string, seq int64) {
	_ = monotonicSetScript.Run(ctx, r.rdb, []string{seenKey(agentID, convoID)}, seq, int(SeenTTL.Seconds())).Err()
}

// GetSeen returns the high-water seq, 0 when unset/expired/error
// (FAIL-OPEN: preflight is skipped, never stalled).
func (r *Redis) GetSeen(ctx context.Context, agentID, convoID string) int64 {
	v, err := r.rdb.Get(ctx, seenKey(agentID, convoID)).Int64()
	if err != nil {
		return 0
	}
	return v
}

// --- compose anchor (cgpool:compose-anchor:<agent>:<convo>) --------------

func anchorKey(agentID, convoID string) string {
	return fmt.Sprintf("cgpool:compose-anchor:%s:%s", agentID, convoID)
}

// RecordComposeAnchor stamps the turn-start moment (unix ms).
// OVERWRITES (each turn start is a fresh anchor, unlike seen).
func (r *Redis) RecordComposeAnchor(ctx context.Context, agentID, convoID string, tsMs int64) {
	_ = r.rdb.Set(ctx, anchorKey(agentID, convoID), tsMs, AnchorTTL).Err()
}

// GetComposeAnchor returns the anchor (unix ms), 0 when unset/expired/error.
func (r *Redis) GetComposeAnchor(ctx context.Context, agentID, convoID string) int64 {
	v, err := r.rdb.Get(ctx, anchorKey(agentID, convoID)).Int64()
	if err != nil {
		return 0
	}
	return v
}

// ClearComposeAnchor removes the anchor after a successful post.
func (r *Redis) ClearComposeAnchor(ctx context.Context, agentID, convoID string) {
	_ = r.rdb.Del(ctx, anchorKey(agentID, convoID)).Err()
}

// --- hold token (cgpool:held:<agent>:<scope>) ----------------------------

func holdKey(agentID, scope string) string {
	return fmt.Sprintf("cgpool:held:%s:%s", agentID, scope)
}

// RecordHold records that a HELD envelope was shown to the agent for
// scope (e.g. reply:<convoId>), carrying the max peer seq shown.
func (r *Redis) RecordHold(ctx context.Context, agentID, scope string, heldUpToSeq int64) {
	_ = r.rdb.Set(ctx, holdKey(agentID, scope), heldUpToSeq, HoldTTL).Err()
}

// ConsumeHold atomically reads+deletes the token. ok=false when absent.
// Unlike the seen paths this fails OPEN to armed when Redis is down —
// the Node implementation deliberately honors the flag rather than
// block real work (see seen-boundary.ts consumeHold comment).
func (r *Redis) ConsumeHold(ctx context.Context, agentID, scope string) (heldUpToSeq int64, ok bool) {
	v, err := consumeScript.Run(ctx, r.rdb, []string{holdKey(agentID, scope)}).Int64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, false
		}
		// Redis down: fail open to "acknowledged" with seq 0 (preflight
		// re-verifies the room state itself).
		return 0, true
	}
	return v, true
}

// ClearHold drops a lingering token after a clean commit.
func (r *Redis) ClearHold(ctx context.Context, agentID, scope string) {
	_ = r.rdb.Del(ctx, holdKey(agentID, scope)).Err()
}

// --- claim (multi-instance dedupe) ---------------------------------------

// Claim attempts SET NX EX ttl; true when this instance won the claim.
func (r *Redis) Claim(ctx context.Context, key string, ttl time.Duration) bool {
	ok, err := r.rdb.SetNX(ctx, key, "1", ttl).Result()
	return err == nil && ok
}

// --- rate budget (INCR + EXPIRE, fail-open) -------------------------------

// ConsumeTurnToken increments the agent's per-minute turn budget; true
// when within limit. Fail-open: Redis errors grant the token.
func (r *Redis) ConsumeTurnToken(ctx context.Context, agentID string, perMin int64) bool {
	return r.consumeRate(ctx, fmt.Sprintf("cgpool:agent-turn-rate:%s", agentID), perMin)
}

// ConsumeSteerToken is the steer-rate analogue.
func (r *Redis) ConsumeSteerToken(ctx context.Context, agentID string, perMin int64) bool {
	return r.consumeRate(ctx, fmt.Sprintf("cgpool:steer-rate:%s", agentID), perMin)
}

func (r *Redis) consumeRate(ctx context.Context, key string, perMin int64) bool {
	// INCR + EXPIRE-on-first: the same semantics as scheduler.ts
	// consumeAgentTurnToken (EXPIRE only on the first hit of the window).
	pipe := r.rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, TurnRateTTL)
	cmds, err := pipe.Exec(ctx)
	if err != nil {
		return true // fail-open
	}
	if len(cmds) == 0 {
		return true
	}
	count, err := incr.Result()
	if err != nil {
		return true
	}
	return count <= perMin
}
