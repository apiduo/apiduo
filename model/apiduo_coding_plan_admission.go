package model

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

// Coding Plan 准入闸门（设计稿 §8.8–§8.20）。
//
// 一次 Coding 令牌请求的准入按「每分钟请求频控 → 订阅级并发租约 → 短窗/长窗滚动窗口预留 → 月额度预扣」执行：
//   - 并发租约与两个窗口都放在 Redis，用一个 Lua 脚本原子检查与写入，时间统一取 Redis TIME；
//   - 月额度与幂等记录仍在数据库事务里完成（SubscriptionPreConsumeRecord + UserSubscription.AmountUsed），
//     并写入 CodingPlanReservation 作为窗口预留与结算/退款的关联记录；
//   - 任一步失败都会释放前面已占用的状态；Redis 不可用时 fail closed 返回 503 语义的 coding_gate_unavailable。
//
// 预扣只作用于令牌绑定的那一个订阅（不是「用户任意活跃订阅」），普通订阅与 Coding 订阅互不串扣。

const (
	codingPlanConcurrencyLeaseMillis int64 = 15 * 60 * 1000
	codingPlanWindowPruneBatchLimit        = 500
	codingPlanWindowResidueScanLimit       = 500
	codingPlanWindowCounterLimit           = 2000
	// 实测每 1000 条过期成员清理约 3ms Redis 阻塞：10000 条/窗让 60 万残留约 31 轮收敛。
	codingGatePruneBatch = 10000
)

// CodingPlanGateError 是准入闸门的业务错误：Code 取 pkg/apiduo/codingplan 的稳定错误码，
// Status 来自同一份 ErrorSemanticsOf 映射，调用方按 Code 返回 HTTP 语义。
type CodingPlanGateError struct {
	Code      string
	Message   string
	Status    int
	Retryable bool
	// RetryAfter 是 429 响应建议的 Retry-After 秒数（0 表示不提示）。
	RetryAfter int
}

func (e *CodingPlanGateError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newCodingPlanGateError(code string, message string) *CodingPlanGateError {
	semantics, _ := codingplan.ErrorSemanticsOf(code)
	return &CodingPlanGateError{
		Code:       code,
		Message:    message,
		Status:     semantics.Status,
		Retryable:  semantics.Retryable,
		RetryAfter: semantics.RetryAfterSeconds,
	}
}

// CodingPlanAdmissionRequest 是一次 Coding 预扣准入的输入。
type CodingPlanAdmissionRequest struct {
	ModelName      string
	RequestId      string
	UserId         int
	SubscriptionId int
	TokenId        int
	Amount         int64
}

// 仅在 Redis 边界转换。72 位摘要在 604800 个成员中发生碰撞的概率约为 3.9e-11。
func codingGateMember(requestID string) string {
	digest := sha256.Sum256([]byte(requestID))
	var member [12]byte
	base64.RawURLEncoding.Encode(member[:], digest[:9])
	return string(member[:])
}

// 两个滚动窗口在 Redis 里的槽位名沿用 short / long：窗口时长按订阅快照动态传入，
// 不再写死 5h 与 7d；短窗（历史 5h 列）与长窗（历史 week 列）的额度列名保持兼容。
func codingPlanWindowShortZSetKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:short:subscription:%d", subscriptionId)
}

func codingPlanWindowShortQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:short:quota:%d", subscriptionId)
}

func codingPlanWindowLongZSetKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:long:subscription:%d", subscriptionId)
}

func codingPlanWindowLongQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:long:quota:%d", subscriptionId)
}

// 每个窗口的已用额度计数器（active 成员额度之和）。窗口准入/看板原本每请求遍历
// 窗口内全部活跃成员逐个 HGET（持续 60 RPM 时 7 天可达 60 万成员，单条 Lua 阻塞
// 整个 Redis），改为计数器 + 增量清理过期成员后每次 O(过期成员数)≈O(1)。
func codingPlanWindowShortUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:short:used:%d", subscriptionId)
}

func codingPlanWindowLongUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:window:long:used:%d", subscriptionId)
}

func codingPlanConcurrencyKey(subscriptionId int) string {
	return fmt.Sprintf("concurrency:v2:subscription:%d", subscriptionId)
}

func codingPlanSeatConcurrencyKey(subscriptionId, seatID int) string {
	return fmt.Sprintf("concurrency:v2:subscription:%d:seat:%d", subscriptionId, seatID)
}

func codingPlanGateReadyKey() string {
	return "coding:v2:gate:ready"
}

// 大规模重建后按全局节流触发 MEMORY PURGE，尽快把已释放大键的脏页归还给 OS。
func codingPlanGatePurgeKey() string {
	return "coding:v2:gate:purge"
}

func codingPlanGateHoldKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:gate:hold:%d", subscriptionId)
}

func codingPlanConcurrencyKeys(subscriptionId, seatID int) []string {
	keys := []string{codingPlanConcurrencyKey(subscriptionId)}
	if seatID > 0 {
		keys = append(keys, codingPlanSeatConcurrencyKey(subscriptionId, seatID))
	}
	return keys
}

// 订阅级每分钟请求频控（滑动 60 秒窗口）。成员为 codingGateMember(requestId)，score 为到达时间（毫秒）。
func codingPlanRPMKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v2:rpm:subscription:%d", subscriptionId)
}

func codingPlanLegacyRPMKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:rpm:subscription:%d", subscriptionId)
}

// codingPlanAcquireRPMScript 原子检查并记录一次请求的频控计数。
//
// KEYS: 订阅 rpm zset, ready, v1 rpm；ARGV: member, limit（每分钟请求上限，<=0 表示不限制）。
// 同一个 requestId 重复进入视为幂等成功（不重复计数也不刷新位置）。
// 返回: {OK, 0} / {RATE_LIMITED, retryAfterSeconds} / {MIGRATE, legacyMembers} / {GATE_RECOVERING, 0}
var codingPlanAcquireRPMScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 0 then return {'GATE_RECOVERING', 0} end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local windowMs = 60000
local cutoff = now - windowMs
if redis.call('EXISTS', KEYS[3]) == 1 then
  local legacy = redis.call('ZRANGEBYSCORE', KEYS[3], cutoff + 1, '+inf', 'LIMIT', 0, 500)
  if #legacy > 0 then return {'MIGRATE', legacy} end
  redis.call('UNLINK', KEYS[3])
end
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', cutoff)
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then
  return {'OK', 0}
end
local limit = tonumber(ARGV[2])
if limit > 0 and redis.call('ZCARD', KEYS[1]) >= limit then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  local wait = 1
  if oldest and #oldest >= 2 then
    wait = math.ceil((tonumber(oldest[2]) + windowMs - now) / 1000)
    if wait < 1 then wait = 1 end
  end
  return {'RATE_LIMITED', wait}
end
redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('PEXPIRE', KEYS[1], windowMs * 2)
return {'OK', 0}
`)

// RPM 不能从 reservation 推导（例如退款和重置后仍占位）。首次准入分批搬迁，
// 以旧成员仍存在为条件原子转移原始 score；并发搬迁或重试不会复活已释放的成员。
var codingPlanMigrateRPMScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 0 then return redis.error_reply('GATE_RECOVERING') end
for i = 1, #ARGV, 2 do
  local score = redis.call('ZSCORE', KEYS[3], ARGV[i])
  if score then
    redis.call('ZADD', KEYS[1], 'NX', score, ARGV[i+1])
    redis.call('ZREM', KEYS[3], ARGV[i])
  end
end
redis.call('PEXPIRE', KEYS[1], 120000)
return 'OK'
`)

var codingPlanReleaseRPMScript = redis.NewScript(`
redis.call('ZREM', KEYS[1], ARGV[1])
return 'OK'
`)

// used includes unpruned members. Only successful reservations extend the window lifetime.
// Legacy hashes without expiry get a short-lived counter that can be reconstructed.
var codingWindowLimits = fmt.Sprintf(`
local counterLimit, residueLimit, pruneLimit, maintenanceLimit = %d, %d, %d, %d
`, codingPlanWindowCounterLimit, codingPlanWindowResidueScanLimit, codingPlanWindowPruneBatchLimit, codingGatePruneBatch)

var codingWindowCounters = codingWindowLimits + `
local function windowTTL(zsetKey, hashKey)
  local ttl = redis.call('PTTL', hashKey)
  if ttl < 0 then
    local zttl = redis.call('PTTL', zsetKey)
    if zttl >= 0 or ttl == -2 then ttl = zttl end
  end
  return ttl
end
local function storeUsed(zsetKey, hashKey, usedKey, value)
  local ttl = windowTTL(zsetKey, hashKey)
  if ttl == -2 then value = 0 end
  if ttl < 0 then ttl = 60000 end
  redis.call('SET', usedKey, math.max(0, value), 'PX', math.max(1, ttl))
end
local function loadUsed(hashKey, usedKey)
  local raw = redis.call('GET', usedKey)
  if raw then return tonumber(raw), true end
  if redis.call('HLEN', hashKey) > counterLimit then return nil end
  local all = redis.call('HGETALL', hashKey)
  local total = 0
  for i = 2, #all, 2 do
    total = total + math.max(0, tonumber(all[i]) or 0)
  end
  return total, false
end
local function syncUsed(zsetKey, hashKey, usedKey, value, exists)
  local ttl = windowTTL(zsetKey, hashKey)
  if ttl == -2 then
    if exists then redis.call('DEL', usedKey) end
    return 0
  end
  if not exists then
    storeUsed(zsetKey, hashKey, usedKey, value)
  else
    local remaining = redis.call('PTTL', usedKey)
    if ttl < 0 and remaining < 0 then ttl = 60000 end
    if ttl >= 0 and remaining ~= ttl then
      redis.call('PEXPIRE', usedKey, math.max(1, ttl))
    end
  end
  return value
end
local function loadCounters(backlog)
  local short, hasShort = loadUsed(KEYS[2], KEYS[5])
  local long, hasLong = loadUsed(KEYS[4], KEYS[6])
  if not short or not long then return nil, nil, 'COUNTER_MISSING' end
  if backlog then return nil, nil, 'RESIDUE_BACKLOG' end
  return syncUsed(KEYS[1], KEYS[2], KEYS[5], short, hasShort),
         syncUsed(KEYS[3], KEYS[4], KEYS[6], long, hasLong)
end
`

// 限额判断扣除本批未清完的过期成员，不修改活跃窗口的到期时间。
const codingWindowPrune = `
local function pruneAndSubtract(zsetKey, hashKey, usedKey, windowMs, used, now, pruneBatch)
  local cutoff = now - windowMs
  local expired = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff, 'LIMIT', 0, pruneBatch)
  for _, member in ipairs(expired) do
    local value = tonumber(redis.call('HGET', hashKey, member))
    if value and value > 0 then
      used = used - value
    end
    redis.call('ZREM', zsetKey, member)
    redis.call('HDEL', hashKey, member)
  end
  if used < 0 then
    used = 0
  end
  if #expired > 0 then storeUsed(zsetKey, hashKey, usedKey, used) end
  return used, #expired
end
`

const codingWindowResidue = `
local function expiredResidue(zsetKey, hashKey, cutoff, offset)
  local rest = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff, 'LIMIT', offset, residueLimit + 1)
  if #rest > residueLimit then return -1 end
  local total = 0
  for _, member in ipairs(rest) do
    local value = tonumber(redis.call('HGET', hashKey, member))
    if value and value > 0 then
      total = total + value
    end
  end
  return total
end
`

// 写入前先检查双窗，积压或缺计数器分别返回 RESIDUE_BACKLOG / COUNTER_MISSING。
var codingWindowAdmission = codingWindowCounters + codingWindowPrune + codingWindowResidue + `
if redis.call('EXISTS', KEYS[8]) == 0 then return 'GATE_RECOVERING' end
if KEYS[7] and redis.call('EXISTS', KEYS[7]) == 1 then return 'REBUILDING' end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local shortWindowMs, longWindowMs = tonumber(ARGV[3]), tonumber(ARGV[4])
`

const codingWindowAdmissionCounters = `
local pruneBatch = math.max(1, math.min(pruneLimit, tonumber(ARGV[7]) or pruneLimit))
local shortResidue = expiredResidue(KEYS[1], KEYS[2], now - shortWindowMs, pruneBatch)
local longResidue = expiredResidue(KEYS[3], KEYS[4], now - longWindowMs, pruneBatch)
local shortUsed, longUsed, problem = loadCounters(shortResidue < 0 or longResidue < 0)
if problem then return problem end
`

var codingPlanPruneWindowsScript = redis.NewScript(codingWindowCounters + codingWindowPrune + `
if KEYS[7] and redis.call('GET', KEYS[7]) ~= ARGV[4] then return redis.error_reply('gate hold expired') end
local short, long, problem = loadCounters()
if problem then return problem end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local a, b = tonumber(ARGV[1]), tonumber(ARGV[2])
local batch = math.max(1, math.min(maintenanceLimit, tonumber(ARGV[3])))
local usedA, removedA = pruneAndSubtract(KEYS[1], KEYS[2], KEYS[5], a, short, now, batch)
local usedB, removedB = pruneAndSubtract(KEYS[3], KEYS[4], KEYS[6], b, long, now, batch)
return {now, removedA + removedB, usedA, usedB,
  redis.call('ZCOUNT', KEYS[1], '-inf', now - a),
  redis.call('ZCOUNT', KEYS[3], '-inf', now - b)}
`)

// codingPlanReserveWindowsScript 原子检查并预占短窗 / 长窗两个滚动窗口。
//
// KEYS: short zset, short hash, long zset, long hash, short used, long used, hold, ready
// ARGV: member, amount, shortWindowMs, longWindowMs, limitShort, limitLong, pruneBatch
// 返回: OK / DUPLICATE_REQUEST / WINDOW_5H_EXCEEDED / WINDOW_WEEK_EXCEEDED / INVALID_AMOUNT
var codingPlanReserveWindowsScript = redis.NewScript(codingWindowAdmission + codingWindowAdmissionCounters + `
local amount = tonumber(ARGV[2])
if amount == nil or amount <= 0 then
  return 'INVALID_AMOUNT'
end
local ttlShort = shortWindowMs * 2
local ttlLong = longWindowMs * 2
local function refreshWindowTTL()
  redis.call('PEXPIRE', KEYS[1], ttlShort)
  redis.call('PEXPIRE', KEYS[2], ttlShort)
  redis.call('PEXPIRE', KEYS[3], ttlLong)
  redis.call('PEXPIRE', KEYS[4], ttlLong)
end
if redis.call('HEXISTS', KEYS[2], ARGV[1]) == 1 then
  refreshWindowTTL()
  redis.call('PEXPIRE', KEYS[5], ttlShort)
  redis.call('PEXPIRE', KEYS[6], ttlLong)
  return 'DUPLICATE_REQUEST'
end

local usedShort = pruneAndSubtract(KEYS[1], KEYS[2], KEYS[5], shortWindowMs, shortUsed, now, pruneBatch)
local usedLong = pruneAndSubtract(KEYS[3], KEYS[4], KEYS[6], longWindowMs, longUsed, now, pruneBatch)
local activeShort = usedShort - shortResidue
local activeLong = usedLong - longResidue
if activeShort + amount > tonumber(ARGV[5]) then
  return 'WINDOW_5H_EXCEEDED'
end
if activeLong + amount > tonumber(ARGV[6]) then
  return 'WINDOW_WEEK_EXCEEDED'
end

redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('HSET', KEYS[2], ARGV[1], ARGV[2])
redis.call('ZADD', KEYS[3], now, ARGV[1])
redis.call('HSET', KEYS[4], ARGV[1], ARGV[2])
redis.call('SET', KEYS[5], usedShort + amount, 'PX', ttlShort)
redis.call('SET', KEYS[6], usedLong + amount, 'PX', ttlLong)
refreshWindowTTL()
return 'OK'
`)

// 两个调整脚本的末三个参数是 reservedAtMs、同代标记和正金额标记。loadCounters
// 可能修复计数器与 TTL，因此必须在它之前完成两个窗口的只读预检。
const codingWindowMemberCheck = `
local reservedAt = tonumber(ARGV[#ARGV-2])
local eligible = ARGV[#ARGV-1] == '1' and ARGV[#ARGV] == '1'
local function inspect(z, h, duration)
  local cutoff = now - duration
  local score = redis.call('ZSCORE', z, ARGV[1])
  local amount = redis.call('HGET', h, ARGV[1])
  local expected = eligible and reservedAt > cutoff
  local active = score and tonumber(score) > cutoff and amount
  return {expected=expected, missing=expected and not active, amount=amount, present=score or amount}
end
local short = inspect(KEYS[1], KEYS[2], shortWindowMs)
local long = inspect(KEYS[3], KEYS[4], longWindowMs)
if short.missing or long.missing then return 'MISSING_ACTIVE' end
`

// 绝对目标补偿还要删除旧代、已滚出或已归零的残留成员。
var codingPlanAdjustWindowsScript = redis.NewScript(codingWindowCounters + `
if redis.call('EXISTS', KEYS[7]) == 1 then return redis.error_reply('REBUILDING') end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local shortWindowMs, longWindowMs = tonumber(ARGV[3]), tonumber(ARGV[4])
` + codingWindowMemberCheck + `
if not short.present and not long.present then return 'MISSING' end
local shortUsed, longUsed, problem = loadCounters()
if problem then return problem end
local nextAmount = tonumber(ARGV[2])
local function adjustWindow(z, h, counter, member, used)
  if not member.present then return end
  used = used - (tonumber(member.amount) or 0)
  if member.expected and nextAmount > 0 then
    redis.call('HSET', h, ARGV[1], ARGV[2])
    used = used + nextAmount
  else
    redis.call('ZREM', z, ARGV[1])
    redis.call('HDEL', h, ARGV[1])
  end
  storeUsed(z, h, counter, used)
end
adjustWindow(KEYS[1], KEYS[2], KEYS[5], short, shortUsed)
adjustWindow(KEYS[3], KEYS[4], KEYS[6], long, longUsed)
return 'OK'
`)

// 发送前只对预期仍在窗内的成员做限额检查和正差额预扣。
var codingPlanAdjustWindowsCheckedScript = redis.NewScript(codingWindowAdmission + codingWindowMemberCheck + `
local delta = tonumber(ARGV[2])
if delta == nil or delta <= 0 then return 'INVALID_DELTA' end
if not short.expected and not long.expected then return 'MISSING' end
local limitShort = tonumber(ARGV[5])
local limitLong = tonumber(ARGV[6])
` + codingWindowAdmissionCounters + `
local usedShort = pruneAndSubtract(KEYS[1], KEYS[2], KEYS[5], shortWindowMs, shortUsed, now, pruneBatch)
local usedLong = pruneAndSubtract(KEYS[3], KEYS[4], KEYS[6], longWindowMs, longUsed, now, pruneBatch)
local activeShort = usedShort - shortResidue
local activeLong = usedLong - longResidue
if short.expected and limitShort > 0 and activeShort + delta > limitShort then
  return 'WINDOW_5H_EXCEEDED'
end
if long.expected and limitLong > 0 and activeLong + delta > limitLong then
  return 'WINDOW_WEEK_EXCEEDED'
end
if short.expected then
  redis.call('HSET', KEYS[2], ARGV[1], string.format('%d', (tonumber(short.amount) or 0) + delta))
  storeUsed(KEYS[1], KEYS[2], KEYS[5], usedShort + delta)
end
if long.expected then
  redis.call('HSET', KEYS[4], ARGV[1], string.format('%d', (tonumber(long.amount) or 0) + delta))
  storeUsed(KEYS[3], KEYS[4], KEYS[6], usedLong + delta)
end
return 'OK'
`)

// codingPlanReleaseWindowsScript 释放该请求在两个窗口里的全部占用（退款路径）。
var codingPlanReleaseWindowsScript = redis.NewScript(codingWindowCounters + `
if redis.call('EXISTS', KEYS[7]) == 1 then return redis.error_reply('REBUILDING') end
local shortUsed, longUsed, problem = loadCounters()
if problem then return problem end
local function release(zsetKey, hashKey, usedKey, used)
  local current = redis.call('HGET', hashKey, ARGV[1])
  redis.call('ZREM', zsetKey, ARGV[1])
  if current then
    redis.call('HDEL', hashKey, ARGV[1])
    storeUsed(zsetKey, hashKey, usedKey, used - (tonumber(current) or 0))
  end
end
release(KEYS[1], KEYS[2], KEYS[5], shortUsed)
release(KEYS[3], KEYS[4], KEYS[6], longUsed)
for i = 8, #KEYS do redis.call('ZREM', KEYS[i], ARGV[1]) end
return 'OK'
`)

// 已准入的请求可以在降限后续租，缺失的席位成员仅在有空位时补入。
var codingPlanAcquireConcurrencyScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[4]) == 0 then return 'GATE_RECOVERING' end
if redis.call('EXISTS', KEYS[3]) == 1 then return 'REBUILDING' end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local id, lease, seatLimit = ARGV[1], tonumber(ARGV[3]), tonumber(ARGV[4])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if seatLimit > 0 then redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now) end
local held = redis.call('ZSCORE', KEYS[1], id)
if not held and redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
  return 'CONCURRENCY_EXCEEDED'
end
local addSeat = seatLimit > 0 and (redis.call('ZCARD', KEYS[2]) < seatLimit or
  (held and redis.call('ZSCORE', KEYS[2], id)))
if not held and seatLimit > 0 and not addSeat then return 'SEAT_CONCURRENCY_EXCEEDED' end
redis.call('ZADD', KEYS[1], now + lease, id)
redis.call('PEXPIRE', KEYS[1], lease * 4)
if addSeat then
  redis.call('ZADD', KEYS[2], now + lease, id)
  redis.call('PEXPIRE', KEYS[2], lease * 4)
end
return 'OK'
`)

var codingPlanReleaseConcurrencyScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return redis.error_reply('REBUILDING') end
for i = 2, #KEYS do redis.call('ZREM', KEYS[i], ARGV[1]) end
return 'OK'
`)

var codingPlanRenewConcurrencyScript = redis.NewScript(`
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local lease = tonumber(ARGV[2])
for i, key in ipairs(KEYS) do
  if not redis.call('ZSCORE', key, ARGV[1]) then
    if i == 1 then return 'MISSING' end
    return 'PARTIAL'
  end
  redis.call('ZADD', key, now + lease, ARGV[1])
  redis.call('PEXPIRE', key, lease * 4)
end
return 'OK'
`)

// CodingPlanGateUsage 是订阅当前滚动窗口、并发租约与每分钟请求频控的实时占用。
type CodingPlanGateUsage struct {
	Window5hUsed      int64
	WindowWeekUsed    int64
	ConcurrencyActive int
	RPMUsed           int
	// 滚动窗口的释放/清空时间（秒级 Unix 时间戳，无活跃占用时为 0）：
	// ReleaseAt = 最早一笔活跃用量滚出窗口（已用开始下降、额度开始恢复）；
	// ResetAt   = 当前全部活跃用量滚出窗口（已用归零）。
	ShortWindowReleaseAt int64
	ShortWindowResetAt   int64
	LongWindowReleaseAt  int64
	LongWindowResetAt    int64
}

var codingPlanGateUsageScript = redis.NewScript(codingWindowLimits + codingWindowResidue + `
if redis.call('EXISTS', KEYS[9]) == 0 then return redis.error_reply('GATE_RECOVERING') end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
-- 窗口 ZSET 的 score 是请求开始时间，活跃区间为 score > now - windowMs；
-- 并发 ZSET 的 score 是租约到期时间，活跃区间为 score > now。
-- 时间戳为整数毫秒：score > cutoff 等价于 score >= cutoff + 1，兼容不支持 '(' 排他的实现。
-- 已用额度优先读 used 计数器再减去尚未清理的过期成员；earliest/latest 用两条 LIMIT 1
-- 的范围查询，整体 O(过期残留数) 而不是遍历窗口内全部活跃成员。只读，不修改 Redis。
local function activeSum(zsetKey, hashKey, usedKey, cutoff)
  local raw = redis.call('GET', usedKey)
  if raw then
    local total = tonumber(raw)
    if not total then return nil, 'COUNTER_MISSING' end
    local residue = expiredResidue(zsetKey, hashKey, cutoff, 0)
    if residue < 0 then return nil, 'RESIDUE_BACKLOG' end
    return math.max(0, total - residue)
  end
  if redis.call('HLEN', hashKey) > counterLimit or redis.call('ZCARD', zsetKey) > counterLimit then
    return nil, 'COUNTER_MISSING'
  end
  local members = redis.call('ZRANGEBYSCORE', zsetKey, cutoff + 1, '+inf', 'LIMIT', 0, counterLimit)
  local total = 0
  for _, member in ipairs(members) do
    local value = tonumber(redis.call('HGET', hashKey, member))
    if value and value > 0 then
      total = total + value
    end
  end
  return total
end
local function activeBounds(zsetKey, cutoff)
  local earliest = redis.call('ZRANGEBYSCORE', zsetKey, cutoff + 1, '+inf', 'WITHSCORES', 'LIMIT', 0, 1)
  local latest = redis.call('ZREVRANGEBYSCORE', zsetKey, '+inf', cutoff + 1, 'WITHSCORES', 'LIMIT', 0, 1)
  local earliestScore = 0
  local latestScore = 0
  if earliest and #earliest >= 2 then
    earliestScore = tonumber(earliest[2])
  end
  if latest and #latest >= 2 then
    latestScore = tonumber(latest[2])
  end
  return earliestScore, latestScore
end
local shortCutoff = now - tonumber(ARGV[1])
local longCutoff = now - tonumber(ARGV[2])
local shortUsed, shortError = activeSum(KEYS[1], KEYS[2], KEYS[5], shortCutoff)
if shortError then return redis.error_reply(shortError) end
local longUsed, longError = activeSum(KEYS[3], KEYS[4], KEYS[6], longCutoff)
if longError then return redis.error_reply(longError) end
local shortEarliest, shortLatest = activeBounds(KEYS[1], shortCutoff)
local longEarliest, longLatest = activeBounds(KEYS[3], longCutoff)
local active = redis.call('ZCOUNT', KEYS[7], now + 1, '+inf')
local rpmActive = redis.call('ZCOUNT', KEYS[8], now - 60000 + 1, '+inf')
              + redis.call('ZCOUNT', KEYS[10], now - 60000 + 1, '+inf')
return {
  shortUsed,
  longUsed,
  active,
  rpmActive,
  shortEarliest,
  shortLatest,
  longEarliest,
  longLatest,
}
`)

// codingPlanWindowDeadlineAt 把窗口成员的 score（请求开始毫秒）换算成过期后的秒级时间戳。
// 成员在 score + windowMs 及之后不再计入窗口，这里向上取整到秒。
func codingPlanWindowDeadlineAt(scoreMs int64, windowMs int64) int64 {
	if scoreMs <= 0 {
		return 0
	}
	return (scoreMs + windowMs + 999) / 1000
}

func codingPlanGateUsageKeys(sid int) []string {
	return append(codingPlanWindowAllKeys(sid), codingPlanConcurrencyKey(sid), codingPlanRPMKey(sid), codingPlanGateReadyKey(), codingPlanLegacyRPMKey(sid))
}

// GetCodingPlanGateUsage reads live gate usage without pruning or modifying Redis.
//
// shortWindowSeconds/longWindowSeconds 传订阅快照的窗口时长；0 或非法组合回落默认 5h/7d。
func GetCodingPlanGateUsage(subscriptionId int, shortWindowSeconds int64, longWindowSeconds int64) (CodingPlanGateUsage, error) {
	if subscriptionId <= 0 {
		return CodingPlanGateUsage{}, errors.New("invalid Coding Plan subscription id")
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return CodingPlanGateUsage{}, err
	}
	sub := UserSubscription{Id: subscriptionId, CodingWindowShortSeconds: shortWindowSeconds, CodingWindowLongSeconds: longWindowSeconds}
	if err := DB.Select("coding_gate_recovery").Limit(1).Find(&sub).Error; err != nil {
		return CodingPlanGateUsage{}, err
	}
	return sub.codingGateUsage()
}

func (sub *UserSubscription) codingGateUsage() (CodingPlanGateUsage, error) {
	if sub.CodingGateRecovery {
		return CodingPlanGateUsage{}, errCodingGateRebuilding
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return CodingPlanGateUsage{}, err
	}
	shortSeconds, longSeconds := sub.CodingWindowSeconds()
	keys := codingPlanGateUsageKeys(sub.Id)
	result, err := codingPlanGateUsageScript.Run(context.Background(), common.RDB, keys, shortSeconds*1000, longSeconds*1000).Result()
	if err != nil {
		return CodingPlanGateUsage{}, err
	}
	return parseCodingPlanGateUsage(result, shortSeconds, longSeconds)
}

type CodingPlanGateResult struct {
	Usage CodingPlanGateUsage
	Err   error
}

// GetCodingPlanGateUsages preserves subscription order and isolates per-command failures.
func GetCodingPlanGateUsages(ctx context.Context, subs []UserSubscription) []CodingPlanGateResult {
	results := make([]CodingPlanGateResult, len(subs))
	if err := codingPlanGateRedisReady(); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	const batchSize = 32
	for start := 0; start < len(subs); start += batchSize {
		batch := subs[start:min(start+batchSize, len(subs))]
		pipe := common.RDB.Pipeline()
		cmds := make([]*redis.Cmd, len(batch))
		for i, sub := range batch {
			short, long := sub.CodingWindowSeconds()
			keys := codingPlanGateUsageKeys(sub.Id)
			cmds[i] = codingPlanGateUsageScript.EvalSha(ctx, pipe, keys, short*1000, long*1000)
		}
		// Pipeline errors surface only at Exec. Retry only cache misses and inspect each command.
		_, _ = pipe.Exec(ctx)
		for i, cmd := range cmds {
			if err := cmd.Err(); err != nil && strings.HasPrefix(err.Error(), "NOSCRIPT ") {
				sub := batch[i]
				short, long := sub.CodingWindowSeconds()
				keys := codingPlanGateUsageKeys(sub.Id)
				cmds[i] = codingPlanGateUsageScript.Eval(ctx, pipe, keys, short*1000, long*1000)
			}
		}
		if pipe.Len() > 0 {
			_, _ = pipe.Exec(ctx)
		}
		_ = pipe.Close()
		for i, cmd := range cmds {
			result := &results[start+i]
			if batch[i].CodingGateRecovery {
				result.Err = errCodingGateRebuilding
				continue
			}
			if err := cmd.Err(); err != nil {
				result.Err = err
				continue
			}
			short, long := batch[i].CodingWindowSeconds()
			result.Usage, result.Err = parseCodingPlanGateUsage(cmd.Val(), short, long)
		}
	}
	return results
}

func parseCodingPlanGateUsage(result any, shortSeconds, longSeconds int64) (CodingPlanGateUsage, error) {
	values, ok := result.([]any)
	if !ok || len(values) != 8 {
		return CodingPlanGateUsage{}, errors.New("invalid Coding Plan gate usage response")
	}
	var nums [8]int64
	for i, value := range values {
		n, ok := value.(int64)
		if !ok {
			return CodingPlanGateUsage{}, errors.New("invalid Coding Plan gate usage value")
		}
		nums[i] = n
	}
	usage := CodingPlanGateUsage{
		Window5hUsed:         nums[0],
		WindowWeekUsed:       nums[1],
		ConcurrencyActive:    int(nums[2]),
		RPMUsed:              int(nums[3]),
		ShortWindowReleaseAt: codingPlanWindowDeadlineAt(nums[4], shortSeconds*1000),
		ShortWindowResetAt:   codingPlanWindowDeadlineAt(nums[5], shortSeconds*1000),
		LongWindowReleaseAt:  codingPlanWindowDeadlineAt(nums[6], longSeconds*1000),
		LongWindowResetAt:    codingPlanWindowDeadlineAt(nums[7], longSeconds*1000),
	}
	return usage, nil
}

func codingPlanGateRedisReady() error {
	if !common.RedisEnabled || common.RDB == nil {
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return nil
}

// codingPlanWindowKeys 返回两个窗口共 4 个基础键（保持历史顺序，测试按索引断言 TTL）。
func codingPlanWindowKeys(subscriptionId int) []string {
	return []string{
		codingPlanWindowShortZSetKey(subscriptionId),
		codingPlanWindowShortQuotaKey(subscriptionId),
		codingPlanWindowLongZSetKey(subscriptionId),
		codingPlanWindowLongQuotaKey(subscriptionId),
	}
}

// codingPlanWindowAllKeys 是 4 个基础键再加两个 used 计数器（KEYS[5]=short used, KEYS[6]=long used）。
func codingPlanWindowAllKeys(subscriptionId int) []string {
	return append(codingPlanWindowKeys(subscriptionId),
		codingPlanWindowShortUsedKey(subscriptionId),
		codingPlanWindowLongUsedKey(subscriptionId),
	)
}

var (
	errCodingGateRebuilding           = newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	errCodingPlanWindowMemberMissing  = errors.New("MISSING_ACTIVE")
	errCodingPlanWindowCounterMissing = errors.New("COUNTER_MISSING")
	errCodingPlanWindowResidueBacklog = errors.New("RESIDUE_BACKLOG")
)

func codingPlanWindowRecoveryRequired(err error) bool {
	return errors.Is(err, errCodingPlanWindowMemberMissing) || errors.Is(err, errCodingPlanWindowCounterMissing) || errors.Is(err, errCodingPlanWindowResidueBacklog)
}

func codingGateCompensationResult(result string, err error) error {
	if err != nil {
		return err
	}
	switch result {
	case "OK", "MISSING":
		return nil
	case "MISSING_ACTIVE":
		return errCodingPlanWindowMemberMissing
	case "COUNTER_MISSING":
		return errCodingPlanWindowCounterMissing
	case "RESIDUE_BACKLOG":
		return errCodingPlanWindowResidueBacklog
	default:
		return errors.New("unexpected Coding Plan gate compensation response")
	}
}

func acquireCodingPlanConcurrency(subscriptionId, seatID int, requestId string, limit, seatLimit int) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	var seatKey string
	if seatID > 0 && seatLimit > 0 {
		seatKey = codingPlanSeatConcurrencyKey(subscriptionId, seatID)
	} else {
		seatLimit = 0
	}
	out, err := codingPlanAcquireConcurrencyScript.Run(context.Background(), common.RDB,
		[]string{codingPlanConcurrencyKey(subscriptionId), seatKey, codingPlanGateHoldKey(subscriptionId), codingPlanGateReadyKey()},
		codingGateMember(requestId), limit, codingPlanConcurrencyLeaseMillis, seatLimit,
	).Result()
	if err != nil {
		common.SysLog(common.LogText("Coding Plan concurrency gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := out.(string)
	switch result {
	case "OK":
		return nil
	case "REBUILDING", "GATE_RECOVERING":
		return errCodingGateRebuilding
	case "SEAT_CONCURRENCY_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeSeatConcurrencyExhausted, "Coding Plan seat concurrency limit reached")
	case "CONCURRENCY_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeConcurrencyExhausted, "Coding Plan concurrency limit reached")
	default:
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
}

// RenewCodingPlanConcurrencyLease 为执行中的长请求续租订阅和席位并发租约。
//
// 并发租约默认 15 分钟，执行期心跳按租约的 1/3 间隔续租；仅当成员仍存在时才续，
// 已释放或席位租约缺失时返回 false（不会重新占槽）。Redis 不可用时返回错误。
func RenewCodingPlanConcurrencyLease(subscriptionId, seatID int, requestId string) (bool, error) {
	if subscriptionId <= 0 || strings.TrimSpace(requestId) == "" {
		return false, nil
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return false, err
	}
	out, err := codingPlanRenewConcurrencyScript.Run(context.Background(), common.RDB,
		codingPlanConcurrencyKeys(subscriptionId, seatID),
		codingGateMember(requestId), codingPlanConcurrencyLeaseMillis,
	).Result()
	if err != nil {
		return false, err
	}
	switch result, _ := out.(string); result {
	case "OK":
		return true, nil
	case "MISSING", "PARTIAL":
		return false, nil
	default:
		return false, errors.New("unexpected Coding Plan concurrency renew response")
	}
}

func releaseCodingPlanConcurrency(subscriptionId, seatID int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	return codingGateCompensationResult(codingPlanReleaseConcurrencyScript.Run(context.Background(), common.RDB,
		append([]string{codingPlanGateHoldKey(subscriptionId)}, codingPlanConcurrencyKeys(subscriptionId, seatID)...),
		codingGateMember(requestId),
	).Text())
}

// acquireCodingPlanRPM 申请一次每分钟请求频控额度；limit<=0 时不限制（不占 Redis）。
// 超限返回带动态 Retry-After（到最早成员滑出 60 秒窗口的秒数）的 coding_rate_limited（429）。
func acquireCodingPlanRPM(subscriptionId int, requestId string, limit int) error {
	if limit <= 0 {
		return nil
	}
	ctx := context.Background()
	keys := []string{codingPlanRPMKey(subscriptionId), codingPlanGateReadyKey(), codingPlanLegacyRPMKey(subscriptionId)}
	member := codingGateMember(requestId)
	values, err := codingPlanAcquireRPMScript.Run(ctx, common.RDB, keys, member, limit).Slice()
	for err == nil && len(values) == 2 && values[0] == "MIGRATE" {
		legacy, ok := values[1].([]any)
		if !ok || len(legacy) == 0 {
			return errCodingGateRebuilding
		}
		pairs := make([]any, 0, len(legacy)*2)
		for _, old := range legacy {
			id, ok := old.(string)
			if !ok {
				return errCodingGateRebuilding
			}
			pairs = append(pairs, id, codingGateMember(id))
		}
		err = codingPlanMigrateRPMScript.Run(ctx, common.RDB, keys, pairs...).Err()
		if err != nil {
			break
		}
		values, err = codingPlanAcquireRPMScript.Run(ctx, common.RDB, keys, member, limit).Slice()
	}
	if err != nil {
		common.SysLog(common.LogText("Coding Plan rate limit gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	if len(values) != 2 {
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := values[0].(string)
	switch result {
	case "OK":
		return nil
	case "GATE_RECOVERING":
		return errCodingGateRebuilding
	case "RATE_LIMITED":
		gateErr := newCodingPlanGateError(codingplan.CodeRateLimited, "Coding Plan request rate limit reached")
		if wait, ok := values[1].(int64); ok && wait > 0 {
			gateErr.RetryAfter = int(wait)
		}
		return gateErr
	default:
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
}

func releaseCodingPlanRPM(subscriptionId int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	return codingPlanReleaseRPMScript.Run(context.Background(), common.RDB,
		[]string{codingPlanRPMKey(subscriptionId)},
		codingGateMember(requestId),
	).Err()
}

func releaseCodingPlanFailedAdmission(subscriptionId, seatID int, requestId string) {
	rpmErr := releaseCodingPlanRPM(subscriptionId, requestId)
	releaseErr := releaseCodingPlanGateState(subscriptionId, seatID, requestId)
	// 准入未提交，窗口清理留待补偿时也要归还本次租约。
	if codingPlanWindowRecoveryRequired(releaseErr) {
		releaseErr = errors.Join(releaseErr, releaseCodingPlanConcurrency(subscriptionId, seatID, requestId))
	}
	err := errors.Join(rpmErr, releaseErr)
	if err == nil {
		return
	}
	common.SysLog(common.LogText("Coding Plan admission cleanup pending for request %s: %s", requestId, err.Error()))
	event := CodingPlanGateCompensation{EventKey: "release:" + requestId, UserSubscriptionId: subscriptionId, SeatId: seatID, RequestId: requestId, Kind: gateReleaseAll}
	if err := EnqueueCodingPlanGateCompensation(DB, &event); err != nil {
		common.SysLog(common.LogText("Coding Plan admission cleanup enqueue failed for request %s: %s", requestId, err.Error()))
	}
}

func reserveCodingPlanWindows(subscriptionId int, requestId string, amount int64, limitShort int64, limitLong int64, shortWindowSeconds int64, longWindowSeconds int64) error {
	shortSeconds, longSeconds := EffectiveCodingWindowSeconds(shortWindowSeconds, longWindowSeconds)
	out, err := codingPlanReserveWindowsScript.Run(context.Background(), common.RDB,
		append(codingPlanWindowAllKeys(subscriptionId), codingPlanGateHoldKey(subscriptionId), codingPlanGateReadyKey()),
		codingGateMember(requestId), amount, shortSeconds*1000, longSeconds*1000, limitShort, limitLong, codingPlanWindowPruneBatchLimit,
	).Result()
	if err != nil {
		common.SysLog(common.LogText("Coding Plan window gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := out.(string)
	switch result {
	case "OK", "DUPLICATE_REQUEST":
		return nil
	case "COUNTER_MISSING":
		return errCodingPlanWindowCounterMissing
	case "RESIDUE_BACKLOG":
		return errCodingPlanWindowResidueBacklog
	case "REBUILDING", "GATE_RECOVERING":
		return errCodingGateRebuilding
	case "WINDOW_5H_EXCEEDED":
		return newCodingPlanGateError(codingplan.Code5hWindowExhausted, "Coding Plan 5h window quota exhausted")
	case "WINDOW_WEEK_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeWeekWindowExhausted, "Coding Plan weekly window quota exhausted")
	case "INVALID_AMOUNT":
		return newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan quota amount is invalid")
	default:
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
}

func adjustCodingPlanWindowsChecked(sub *UserSubscription, r *CodingPlanReservation, delta int64) error {
	short, long := sub.CodingWindowSeconds()
	out, err := codingPlanAdjustWindowsCheckedScript.Run(context.Background(), common.RDB,
		append(codingPlanWindowAllKeys(sub.Id), codingPlanGateHoldKey(sub.Id), codingPlanGateReadyKey()),
		codingGateMember(r.RequestId), delta, short*1000, long*1000, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, codingPlanWindowPruneBatchLimit,
		r.ReservedAt*1000, r.WindowGeneration == sub.CodingWindowGeneration, r.ReservedQuota > 0,
	).Result()
	if err != nil {
		return err
	}
	switch result, _ := out.(string); result {
	case "OK", "MISSING":
		return nil
	case "MISSING_ACTIVE":
		return errCodingPlanWindowMemberMissing
	case "COUNTER_MISSING":
		return errCodingPlanWindowCounterMissing
	case "RESIDUE_BACKLOG":
		return errCodingPlanWindowResidueBacklog
	case "REBUILDING", "GATE_RECOVERING":
		return errCodingGateRebuilding
	case "WINDOW_5H_EXCEEDED":
		return newCodingPlanGateError(codingplan.Code5hWindowExhausted, "Coding Plan 5h window quota exhausted")
	case "WINDOW_WEEK_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeWeekWindowExhausted, "Coding Plan weekly window quota exhausted")
	default:
		return errors.New("unexpected Coding Plan window adjust response")
	}
}

// 清窗和发布代际必须原子完成，防止旧请求提交后的补写跨过重置边界。
var codingPlanClearWindowsScript = redis.NewScript(`
if redis.call('GET', KEYS[8]) ~= ARGV[1] then return redis.error_reply('HOLD_LOST') end
local current = tonumber(redis.call('GET', KEYS[7]) or '0')
if current > tonumber(ARGV[2]) then return 'STALE_GENERATION' end
redis.call('SET', KEYS[7], ARGV[2], 'PX', ARGV[3])
redis.call('UNLINK', unpack(KEYS, 1, 6))
return 'OK'
`)

func clearCodingPlanWindows(subscriptionId int, owner string, generation int) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	hold := codingPlanGateHoldKey(subscriptionId)
	keys := append(codingPlanWindowAllKeys(subscriptionId), hold+":generation", hold)
	result, err := codingPlanClearWindowsScript.Run(context.Background(), common.RDB, keys, owner, generation, codingPlanConcurrencyLeaseMillis*4).Text()
	if err != nil {
		return err
	}
	if result != "OK" {
		return fmt.Errorf("Coding Plan reset rejected: %s", result)
	}
	return nil
}

func releaseCodingPlanGateState(subscriptionId, seatID int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	keys := append(codingPlanWindowAllKeys(subscriptionId), codingPlanGateHoldKey(subscriptionId))
	keys = append(keys, codingPlanConcurrencyKeys(subscriptionId, seatID)...)
	return codingGateCompensationResult(codingPlanReleaseWindowsScript.Run(context.Background(), common.RDB, keys, codingGateMember(requestId)).Text())
}

// PreConsumeCodingPlanSubscription 是 Coding 令牌请求的唯一预扣入口：
// 只作用于令牌绑定的订阅，同时完成订阅级并发、5h/周窗口与月额度预扣。
//
// 与上游 PreConsumeUserSubscription 的差异：
//   - 订阅由调用方指定（令牌绑定），不再按 end_time asc 选用户任意活跃订阅；
//   - 额度不足时返回稳定错误码 coding_monthly_quota_exhausted，而不是笼统的 insufficient。
func PreConsumeCodingPlanSubscription(req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, error) {
	return admitCodingPlan(req, false)
}

func AdmitFreeCodingPlanRequest(req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, error) {
	return admitCodingPlan(req, true)
}

func admitCodingPlan(req CodingPlanAdmissionRequest, free bool) (*SubscriptionPreConsumeResult, error) {
	if req.UserId <= 0 || req.SubscriptionId <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	if strings.TrimSpace(req.RequestId) == "" {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is empty")
	}
	if (free && req.Amount != 0) || (!free && req.Amount <= 0) {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan quota amount must be greater than 0")
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return nil, err
	}

	// 先观察本版 ready，再读恢复标记，避免跨过首次发布使用标记前的订阅快照。
	if common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1 {
		return nil, errCodingGateRebuilding
	}

	// 幂等前置：同一 requestId 已有预扣记录时原样返回，不再占用任何 Redis 状态。
	var existing SubscriptionPreConsumeRecord
	query := DB.Where("request_id = ?", req.RequestId).Limit(1).Find(&existing)
	if query.Error != nil {
		return nil, query.Error
	}
	var replay *SubscriptionPreConsumeResult
	if query.RowsAffected > 0 {
		var err error
		replay, err = codingPlanExistingPreConsumeResult(DB, &existing, req)
		if err != nil {
			return nil, err
		}
	}

	var sub UserSubscription
	if err := DB.Where("id = ?", req.SubscriptionId).First(&sub).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		return nil, err
	}
	// 重放不经过准入 Lua，清窗也可能先写 Redis。
	pendingReset := sub.UserId == req.UserId && sub.CodingEnabled && sub.CodingResetPending
	if replay != nil || pendingReset {
		if sub.CodingGateRecovery || common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1 {
			return nil, errCodingGateRebuilding
		}
	}
	if pendingReset {
		if _, err := FinishPendingCodingPlanReset(sub.Id); err != nil {
			return nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
		if err := DB.First(&sub, req.SubscriptionId).Error; err != nil || sub.CodingResetPending || sub.CodingGateRecovery {
			return nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
	}
	if replay != nil {
		lease := sub.codingPlanAdmissionLease(req)
		replay.CodingSeatConcurrencyLease = lease.seatID > 0 && lease.seatLimit > 0
		return replay, nil
	}
	now := GetDBTimestamp()
	if sub.UserId != req.UserId || !sub.CodingEnabled {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	if sub.Status != "active" || sub.EndTime <= now {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
	}
	if sub.CodingGateRecovery {
		return nil, errCodingGateRebuilding
	}
	if sub.CodingConcurrencyLimit <= 0 || sub.CodingWindow5hQuota <= 0 || sub.CodingWindowWeekQuota <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan limit configuration is invalid")
	}

	// 1) 每分钟请求频控（limit=0 表示不限制，不触碰 Redis）
	if err := acquireCodingPlanRPM(sub.ID(), req.RequestId, sub.CodingRPMLimit); err != nil {
		return nil, err
	}
	lease := sub.codingPlanAdmissionLease(req)
	if err := acquireCodingPlanConcurrency(sub.ID(), lease.seatID, req.RequestId, sub.CodingConcurrencyLimit, lease.seatLimit); err != nil {
		// A hold rejection happens before any lease or window write.
		if err == errCodingGateRebuilding {
			if sub.CodingRPMLimit > 0 {
				if cleanupErr := releaseCodingPlanRPM(sub.Id, req.RequestId); cleanupErr != nil {
					common.SysLog(common.LogText("Coding Plan RPM cleanup failed for subscription %d: %s", sub.Id, cleanupErr.Error()))
				}
			}
			return nil, err
		}
		releaseCodingPlanFailedAdmission(sub.ID(), lease.seatID, req.RequestId)
		return nil, err
	}
	// 3) 短窗 / 长窗滚动窗口预留（时长取订阅快照，零值/脏值回落默认 5h / 7d）
	shortSeconds, longSeconds := sub.CodingWindowSeconds()
	if req.Amount > 0 {
		reserve := func() error {
			return reserveCodingPlanWindows(sub.Id, req.RequestId, req.Amount, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, shortSeconds, longSeconds)
		}
		err := reserve()
		if codingPlanWindowRecoveryRequired(err) {
			// 重建只恢复已提交的请求，本次尚未入库，必须重新竞争两层租约。
			if rebuildErr := RebuildCodingPlanGateState(sub.Id); rebuildErr != nil {
				common.SysLog(common.LogText("Coding Plan admission recovery failed for subscription %d (%s): %s", sub.Id, err.Error(), rebuildErr.Error()))
				err = newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
			} else if err = acquireCodingPlanConcurrency(sub.Id, lease.seatID, req.RequestId, sub.CodingConcurrencyLimit, lease.seatLimit); err == nil {
				if err = reserve(); codingPlanWindowRecoveryRequired(err) {
					err = newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
				}
			}
		}
		if err != nil {
			releaseCodingPlanFailedAdmission(sub.ID(), lease.seatID, req.RequestId)
			return nil, err
		}
	}
	// 4) 数据库月额度预扣 + reservation 记录
	result, duplicate, err := preConsumeCodingPlanSubscriptionTx(req, now, lease)
	if err != nil {
		releaseCodingPlanFailedAdmission(sub.ID(), lease.seatID, req.RequestId)
		return nil, err
	}
	if !duplicate {
		ensureCodingPlanAdmissionMembers(&sub, now, req, lease)
	}
	return result, nil
}

var codingWindowEnsure = codingWindowCounters + `
local function ensureWindow(z, h, used, id, score, amount, ttl)
  local inserted = redis.call('HSETNX', h, id, amount)
  redis.call('ZADD', z, 'NX', score, id)
  redis.call('PEXPIRE', z, ttl)
  redis.call('PEXPIRE', h, ttl)
  if redis.call('PEXPIRE', used, ttl) == 0 then
    local value = loadUsed(h, used)
    if value then storeUsed(z, h, used, value) end
  elseif inserted == 1 then
    redis.call('INCRBY', used, amount)
  end
end
`

// 重建的末次扫描可能早于预扣提交。只补缺失的成员，已有金额和窗口起点均不覆盖。
var codingGateEnsureMemberScript = redis.NewScript(codingWindowEnsure + `
if redis.call('EXISTS', KEYS[9]) == 1 then return 'RETRY' end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local generation = tonumber(redis.call('GET',KEYS[10]) or '0')
if tonumber(ARGV[3]) > 0 and generation <= tonumber(ARGV[7]) then
  for i = 0,1 do
    local z,h,used = KEYS[1+3*i],KEYS[2+3*i],KEYS[3+3*i]
    local ttl = tonumber(ARGV[4+i])*2
    ensureWindow(z, h, used, ARGV[1], ARGV[2], ARGV[3], ttl)
  end
end
local lease = tonumber(ARGV[6])
for i = 7,8 do
  if KEYS[i] ~= '' then
    redis.call('ZADD',KEYS[i],now+lease,ARGV[1])
    redis.call('PEXPIRE',KEYS[i],lease*4)
  end
end
return 'OK'
`)

func ensureCodingPlanAdmissionMembers(sub *UserSubscription, reservedAt int64, req CodingPlanAdmissionRequest, lease codingPlanAdmissionLease) {
	sid := sub.Id
	if err := codingPlanGateRedisReady(); err != nil {
		common.SysLog(common.LogText("Coding Plan gate repair failed for subscription %d: %s", sid, err.Error()))
		return
	}
	seatKey := ""
	if lease.seatID > 0 && lease.seatLimit > 0 {
		seatKey = codingPlanSeatConcurrencyKey(sid, lease.seatID)
	}
	keys := []string{
		codingPlanWindowShortZSetKey(sid), codingPlanWindowShortQuotaKey(sid), codingPlanWindowShortUsedKey(sid),
		codingPlanWindowLongZSetKey(sid), codingPlanWindowLongQuotaKey(sid), codingPlanWindowLongUsedKey(sid),
		codingPlanConcurrencyKey(sid), seatKey, codingPlanGateHoldKey(sid), codingPlanGateHoldKey(sid) + ":generation",
	}
	short, long := sub.CodingWindowSeconds()
	member := codingGateMember(req.RequestId)
	for attempt := range 20 {
		if attempt > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		result, err := codingGateEnsureMemberScript.Run(context.Background(), common.RDB, keys,
			member, reservedAt*1000, req.Amount, short*1000, long*1000,
			codingPlanConcurrencyLeaseMillis, lease.generation).Text()
		if err != nil {
			common.SysLog(common.LogText("Coding Plan gate repair failed for subscription %d: %s", sid, err.Error()))
			return
		}
		if result == "OK" {
			return
		}
	}
	common.SysLog(common.LogText("Coding Plan gate repair timed out for subscription %d", sid))
}

type codingPlanAdmissionLease struct {
	seatID, seatLimit       int
	concurrency, generation int
}

// 预读不加锁，真正准入时在订阅、席位锁内核对实际使用的并发限制。
func (sub *UserSubscription) codingPlanAdmissionLease(req CodingPlanAdmissionRequest) codingPlanAdmissionLease {
	lease := codingPlanAdmissionLease{concurrency: sub.CodingConcurrencyLimit, generation: sub.CodingWindowGeneration}
	if sub.CodingTeamSeats <= 0 {
		return lease
	}
	var seat CodingPlanSeat
	err := DB.Table(DB.NamingStrategy.TableName("CodingPlanToken")+" AS t").
		Select("s.id, s.concurrency_limit").
		Joins("JOIN "+DB.NamingStrategy.TableName("CodingPlanSeat")+" AS s ON s.id = t.seat_id AND s.user_subscription_id = t.user_subscription_id").
		Where("t.id = ? AND t.user_id = ? AND t.user_subscription_id = ? AND t.seat_id > 0", req.TokenId, req.UserId, sub.Id).
		Take(&seat).Error
	if err == nil {
		lease.seatID, lease.seatLimit = seat.Id, seat.effectiveConcurrencyLimit(sub)
	}
	return lease
}

// ID 为 UserSubscription 当前 Id 的访问器（gorm 模型字段名为 Id）。
func (s *UserSubscription) ID() int {
	if s == nil {
		return 0
	}
	return s.Id
}

// 重放只核对原请求归属，复用预扣时的席位快照。旧记录缺少 reservation 时席位为 0。
func codingPlanExistingPreConsumeResult(db *gorm.DB, record *SubscriptionPreConsumeRecord, req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, error) {
	if record.UserId != req.UserId || record.UserSubscriptionId != req.SubscriptionId {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is already bound to another Coding Plan subscription")
	}
	var reservation CodingPlanReservation
	query := db.Where("request_id = ?", req.RequestId).Limit(1).Find(&reservation)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected > 0 && (reservation.UserId != req.UserId || reservation.UserSubscriptionId != req.SubscriptionId || reservation.TokenId != req.TokenId) {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is already bound to another Coding Plan token")
	}
	if (req.Amount == 0) != (record.PreConsumed == 0) {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan request quota does not match the original admission")
	}
	if record.Status == "refunded" {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "subscription pre-consume already refunded")
	}
	var sub UserSubscription
	if err := db.Where("id = ?", record.UserSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	return &SubscriptionPreConsumeResult{
		UserSubscriptionId: sub.Id,
		CodingSeatId:       reservation.SeatId,
		PreConsumed:        record.PreConsumed,
		AmountTotal:        sub.AmountTotal,
		AmountUsedBefore:   sub.AmountUsed,
		AmountUsedAfter:    sub.AmountUsed,
	}, nil
}

// 预扣事务提交即授权截点。订阅锁与停用/归档串行化，令牌和席位均用当前读，避免沿用旧快照。
func codingPlanAdmissionSeat(tx *gorm.DB, req CodingPlanAdmissionRequest, now int64, sub *UserSubscription, lease codingPlanAdmissionLease) (int, *CodingPlanSeatUsage, error) {
	if req.TokenId <= 0 {
		return 0, nil, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	var token CodingPlanToken
	err := lockForUpdate(tx).Select("seat_id", "status", "expires_at").
		Where("id = ? AND user_id = ? AND user_subscription_id = ?", req.TokenId, req.UserId, req.SubscriptionId).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	if err != nil {
		return 0, nil, err
	}
	switch EffectiveCodingPlanTokenStatus(&token, max(now, common.GetTimestamp())) {
	case CodingPlanTokenStatusRevoked, CodingPlanTokenStatusSuspended:
		return 0, nil, newCodingPlanGateError(codingplan.CodeTokenRevoked, "Coding Plan token has been revoked")
	case CodingPlanTokenStatusExpired:
		return 0, nil, newCodingPlanGateError(codingplan.CodeTokenExpired, "Coding Plan token has expired")
	case CodingPlanTokenStatusActive:
	default:
		return 0, nil, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	if sub.CodingTeamSeats == 0 && token.SeatId == 0 {
		return 0, nil, nil
	}
	if token.SeatId <= 0 {
		return 0, nil, newCodingPlanGateError(codingplan.CodeSeatDisabled, "Coding Plan seat is unavailable")
	}
	seat, err := lockCodingSeat(tx, req.SubscriptionId, token.SeatId)
	if errors.Is(err, errInvalidCodingSeat) || (err == nil && seat.Status != CodingSeatActive) {
		return 0, nil, newCodingPlanGateError(codingplan.CodeSeatDisabled, "Coding Plan seat is unavailable")
	}
	if err != nil {
		return 0, nil, err
	}
	if limit := seat.effectiveConcurrencyLimit(sub); limit > 0 && (lease.seatID != seat.Id || lease.seatLimit == 0 || lease.seatLimit > limit) {
		return 0, nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	if seat.BudgetMode == CodingSeatBudgetEnforced {
		usage, err := lockCodingSeatUsage(tx, req.SubscriptionId, seat.Id)
		if err != nil {
			return 0, nil, err
		}
		if req.Amount > seat.BudgetQuota-usage.SettledQuota-usage.ReservedQuota {
			return 0, nil, newCodingPlanGateError(codingplan.CodeSeatBudgetExhausted, "Coding Plan seat budget exhausted")
		}
		return token.SeatId, &usage, nil
	}
	return token.SeatId, nil, nil
}

// preConsumeCodingPlanSubscriptionTx 在数据库事务内完成月额度预扣并写入 reservation 记录。
func preConsumeCodingPlanSubscriptionTx(req CodingPlanAdmissionRequest, now int64, lease codingPlanAdmissionLease) (*SubscriptionPreConsumeResult, bool, error) {
	result := &SubscriptionPreConsumeResult{}
	duplicate := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", req.SubscriptionId).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return err
		}
		if sub.CodingGateRecovery {
			return errCodingGateRebuilding
		}
		var existing SubscriptionPreConsumeRecord
		query := lockForUpdate(tx).Where("request_id = ?", req.RequestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			var err error
			result, err = codingPlanExistingPreConsumeResult(tx, &existing, req)
			if err == nil {
				result.CodingSeatConcurrencyLease = lease.seatID > 0 && lease.seatLimit > 0
			}
			duplicate = true
			return err
		}

		if sub.UserId != req.UserId || !sub.CodingEnabled {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		if sub.Status != "active" || sub.EndTime <= max(now, common.GetTimestamp()) {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
		}
		if sub.CodingResetPending || sub.CodingWindowGeneration != lease.generation || sub.CodingConcurrencyLimit < lease.concurrency {
			return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
		var seatID int
		var usage *CodingPlanSeatUsage
		if sub.CodingTeamSeats > 0 || req.Amount == 0 {
			var err error
			seatID, usage, err = codingPlanAdmissionSeat(tx, req, now, &sub, lease)
			if err != nil {
				return err
			}
		}
		if sub.CodingTeamSeats <= 0 {
			plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
			if err != nil {
				return err
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
				return err
			}
		}
		usedBefore := sub.AmountUsed
		if req.Amount > 0 && sub.AmountTotal > 0 {
			if sub.AmountTotal-usedBefore < req.Amount {
				return newCodingPlanGateError(codingplan.CodeMonthlyQuotaExhausted, "Coding Plan monthly quota exhausted")
			}
		}

		record := &SubscriptionPreConsumeRecord{
			RequestId:          req.RequestId,
			UserId:             req.UserId,
			UserSubscriptionId: sub.Id,
			PreConsumed:        req.Amount,
			Status:             "consumed",
		}
		if err := tx.Create(record).Error; err != nil {
			return err
		}
		modelName := []rune(req.ModelName)
		reservation := &CodingPlanReservation{
			WindowGeneration: sub.CodingWindowGeneration,
			Revision:         1, ModelName: string(modelName[:min(128, len(modelName))]),
			RequestId:          req.RequestId,
			UserId:             req.UserId,
			UserSubscriptionId: sub.Id,
			TokenId:            req.TokenId,
			SeatId:             seatID,
			Window5hReserved:   req.Amount,
			WindowWeekReserved: req.Amount,
			ReservedQuota:      req.Amount,
			Status:             CodingReservationStatusReserved,
			ReservedAt:         now,
			UpdatedAt:          now,
		}
		if err := tx.Create(reservation).Error; err != nil {
			return err
		}
		event := codingEvent(&sub, reservation, "reserve", "")
		event.ReservedDelta = req.Amount
		if err := postCodingUsageWithProjection(tx, &sub, event, usage); err != nil {
			return err
		}

		result.UserSubscriptionId = sub.Id
		result.CodingSeatId = reservation.SeatId
		result.CodingSeatConcurrencyLease = lease.seatID > 0 && lease.seatLimit > 0
		result.PreConsumed = req.Amount
		result.AmountTotal = sub.AmountTotal
		result.AmountUsedBefore = usedBefore
		result.AmountUsedAfter = sub.AmountUsed
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return result, duplicate, nil
}

// TouchCodingPlanReservation 刷新执行中请求的 reservation 时间。
func TouchCodingPlanReservation(requestId string) error {
	if strings.TrimSpace(requestId) == "" || DB == nil {
		return nil
	}
	return DB.Model(&CodingPlanReservation{}).
		Where("request_id = ? AND status = ?", requestId, CodingReservationStatusReserved).
		Update("updated_at", GetDBTimestamp()).Error
}

// The first durable intent freezes the reservation amount until settlement commits.
func codingReservationAwaitingIntent(tx *gorm.DB, requestID string) *gorm.DB {
	return tx.Model(&CodingPlanReservation{}).
		Where("request_id = ? AND settlement_pending = ?", requestID, false).
		Where("status = ? OR (status = ? AND settled_at = 0)", CodingReservationStatusReserved, CodingReservationStatusRefunded)
}

// SettleCodingPlanReservation commits the net charge once. A late settlement keeps the refund history.
func SettleCodingPlanReservation(requestId string, delta int64) error {
	// Commit the intent first so a process exit during the funds transaction is recoverable.
	intent := map[string]any{"settlement_pending": true, "settlement_delta": delta}
	if err := codingReservationAwaitingIntent(DB, requestId).Updates(intent).Error; err != nil {
		if markErr := codingReservationAwaitingIntent(DB, requestId).Updates(intent).Error; markErr != nil {
			common.SysError(common.LogText("Coding Plan settlement intent failed for request %s: %s", requestId, markErr.Error()))
		}
		return err
	}
	var sub UserSubscription
	var events codingGateEvents
	err := DB.Transaction(func(tx *gorm.DB) error {
		var ref CodingPlanReservation
		if err := tx.Select("user_subscription_id").Where("request_id = ?", requestId).First(&ref).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).First(&sub, ref.UserSubscriptionId).Error; err != nil {
			return err
		}
		var r CodingPlanReservation
		if err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, sub.Id).First(&r).Error; err != nil {
			return err
		}
		if r.Status == CodingReservationStatusSettled || r.SettledAt > 0 {
			if r.SettlementPending || r.SettlementDelta != 0 {
				return tx.Model(&r).Updates(map[string]any{"settlement_pending": false, "settlement_delta": 0}).Error
			}
			return nil
		}
		if !r.SettlementPending || r.SettlementDelta != delta {
			return errors.New("Coding Plan settlement intent changed")
		}
		r.SettlementPending, r.SettlementDelta = false, 0
		if delta > 0 && r.ReservedQuota > math.MaxInt64-delta {
			return errors.New("Coding Plan quota overflow")
		}
		r.SettledQuota = max(r.ReservedQuota+delta, 0)
		r.SettledAt = common.GetTimestamp()
		r.Revision++
		kind := "settle"
		switch r.Status {
		case CodingReservationStatusRefunded:
			// 迟到结算只补月额度与账本，保持 refunded，不重新入窗。
			kind = "late_settle"
		case CodingReservationStatusReserved:
			r.Status = CodingReservationStatusSettled
			if delta != 0 {
				if err := events.enqueue(tx, &r, gateSetWindow, "settle:"+requestId, r.SettledQuota); err != nil {
					return err
				}
			}
			if err := events.enqueue(tx, &r, gateReleaseConcurrency, "settle_release:"+requestId, 0); err != nil {
				return err
			}
		default:
			return errors.New("invalid Coding Plan reservation status")
		}
		if err := tx.Save(&r).Error; err != nil {
			return err
		}
		e := codingEvent(&sub, &r, kind, "")
		if kind == "settle" {
			e.ReservedDelta = -r.ReservedQuota
		}
		e.SettledDelta = r.SettledQuota
		return postCodingUsage(tx, &sub, e)
	})
	if err != nil {
		return err
	}
	events.apply()
	return nil
}

var lastCodingSettlementID atomic.Int64

// RetryPendingCodingPlanSettlements rotates past failures even when timestamps tie.
func RetryPendingCodingPlanSettlements(limit int) error {
	if limit <= 0 {
		limit = 50
	}
	after := lastCodingSettlementID.Load()
	var rows []CodingPlanReservation
	for {
		err := DB.Select("id", "request_id", "settlement_delta").
			Where("settlement_pending = ? AND id > ?", true, after).Order("id").Limit(limit).Find(&rows).Error
		if err != nil {
			return err
		}
		if len(rows) > 0 || after == 0 {
			break
		}
		after = 0
	}
	var first error
	for _, r := range rows {
		if err := SettleCodingPlanReservation(r.RequestId, r.SettlementDelta); err != nil {
			if first == nil {
				first = fmt.Errorf("request %s: %w", r.RequestId, err)
			}
			if touchErr := DB.Model(&r).Where("settlement_pending = ?", true).Update("updated_at", common.GetTimestamp()).Error; touchErr != nil {
				common.SysError(common.LogText("Coding Plan settlement retry timestamp failed for request %s: %s", r.RequestId, touchErr.Error()))
			}
		}
	}
	if len(rows) == limit {
		lastCodingSettlementID.Store(int64(rows[len(rows)-1].Id))
	} else {
		lastCodingSettlementID.Store(0)
	}
	return first
}

// Positive adjustments reserve the Redis windows first. Negative adjustments release only after commit.
func AdjustCodingPlanWindowUsage(requestId string, delta int64) error {
	if delta == 0 {
		return nil
	}
	var prev CodingPlanReservation
	if err := DB.Where("request_id = ?", requestId).First(&prev).Error; err != nil {
		return err
	}
	if prev.Status != CodingReservationStatusReserved || prev.SettlementPending {
		return errors.New("Coding Plan reservation is closed")
	}
	if delta > 0 && (codingPlanGateRedisReady() != nil || common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1) {
		return errCodingGateRebuilding
	}
	var sub UserSubscription
	if err := DB.First(&sub, prev.UserSubscriptionId).Error; err != nil {
		return err
	}
	var enteredAt int64
	if delta > 0 {
		if sub.CodingGateRecovery {
			return errCodingGateRebuilding
		}
		adjust := func() error {
			if prev.ReservedQuota == 0 && prev.WindowGeneration == sub.CodingWindowGeneration {
				short, long := sub.CodingWindowSeconds()
				enteredAt = GetDBTimestamp()
				return reserveCodingPlanWindows(sub.Id, requestId, delta, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, short, long)
			}
			return adjustCodingPlanWindowsChecked(&sub, &prev, delta)
		}
		err := adjust()
		if codingPlanWindowRecoveryRequired(err) {
			if rebuildErr := RebuildCodingPlanGateState(sub.Id); rebuildErr != nil {
				common.SysLog(common.LogText("Coding Plan adjustment recovery failed for subscription %d (%s): %s", sub.Id, err.Error(), rebuildErr.Error()))
				return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
			}
			if err = adjust(); codingPlanWindowRecoveryRequired(err) {
				return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
			}
		}
		if err != nil {
			var gate *CodingPlanGateError
			if errors.As(err, &gate) {
				return gate
			}
			return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
		}
	}
	var events codingGateEvents
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked UserSubscription
		if err := lockForUpdate(tx).First(&locked, sub.Id).Error; err != nil {
			return err
		}
		var record SubscriptionPreConsumeRecord
		if err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, sub.Id).First(&record).Error; err != nil {
			return err
		}
		var r CodingPlanReservation
		if err := lockForUpdate(tx).First(&r, prev.Id).Error; err != nil {
			return err
		}
		if r.Status != CodingReservationStatusReserved || r.SettlementPending || r.Revision != prev.Revision || record.Status == "refunded" || delta < -r.ReservedQuota {
			return errors.New("Coding Plan reservation changed")
		}
		if delta > 0 && locked.CodingGateRecovery {
			return errCodingGateRebuilding
		}
		if delta > 0 && ((locked.AmountTotal > 0 && delta > locked.AmountTotal-locked.AmountUsed) || delta > math.MaxInt64-r.ReservedQuota) {
			return newCodingPlanGateError(codingplan.CodeMonthlyQuotaExhausted, "Coding Plan monthly quota exhausted")
		}
		if enteredAt > 0 {
			// 零预扣首次转正时才入窗，后续补偿与重建沿用本次时间。
			r.ReservedAt = enteredAt
		}
		r.ReservedQuota += delta
		r.Window5hReserved = r.ReservedQuota
		r.WindowWeekReserved = r.ReservedQuota
		r.Revision++
		if err := tx.Save(&r).Error; err != nil {
			return err
		}
		if err := tx.Model(&record).Update("pre_consumed", r.ReservedQuota).Error; err != nil {
			return err
		}
		e := codingEvent(&locked, &r, "reserve_adjust", "")
		e.ReservedDelta = delta
		if err := postCodingUsage(tx, &locked, e); err != nil {
			return err
		}
		return events.enqueue(tx, &r, gateSetWindow, fmt.Sprintf("reserve_adjust:%s:%d", requestId, r.Revision), r.ReservedQuota)
	})
	if err == nil {
		events.apply()
	} else if delta > 0 {
		var rollback codingGateEvents
		key := fmt.Sprintf("reserve_adjust_rollback:%s:%d", requestId, prev.Revision)
		// 同一 revision 可能多次通过 Redis 预调但在月额度校验失败。
		enqueueErr := DB.Transaction(func(tx *gorm.DB) error {
			if err := rollback.enqueue(tx, &prev, gateSetWindow, key, prev.ReservedQuota); err != nil {
				return err
			}
			return tx.Model(&CodingPlanGateCompensation{}).Where("event_key = ? AND resolved_at > 0", rollback[0]).Update("resolved_at", 0).Error
		})
		if enqueueErr != nil {
			common.SysLog(common.LogText("Coding Plan window rollback enqueue failed for request %s: %s", requestId, enqueueErr.Error()))
		} else {
			rollback.apply()
		}
	}
	return err
}

// RefundCodingPlanSubscription 退还一次 Coding 预扣：月额度回冲 + 幂等记录置 refunded +
// reservation 置 refunded + 释放窗口与并发（全部在一个数据库事务内完成，提交后应用 Redis 补偿）。
//
// 不直接复用上游 RefundSubscriptionPreConsume：它在一个事务里再调用会另开事务的
// PostConsumeUserSubscriptionDelta，单连接 SQLite 下会自锁，且锁序不一致。
func RefundCodingPlanSubscription(requestId string) error {
	_, err := refundCodingPlanSubscription(requestId, nil)
	return err
}

// refundCodingPlanSubscription 按可选准入条件退款；eligible 返回 false 时不做任何修改并返回 changed=false。
// 返回 changed=true 表示确实把该请求的预扣/reservation 置为 refunded（或记录不存在但 reservation 已置 refunded）。
func refundCodingPlanSubscription(requestId string, eligible func(*CodingPlanReservation) bool) (bool, error) {
	if strings.TrimSpace(requestId) == "" || DB == nil {
		return false, nil
	}
	var ref CodingPlanReservation
	q := DB.Where("request_id = ?", requestId).Limit(1).Find(&ref)
	if q.Error != nil {
		return false, q.Error
	}
	if q.RowsAffected == 0 {
		var rec SubscriptionPreConsumeRecord
		q = DB.Where("request_id = ?", requestId).Limit(1).Find(&rec)
		if q.Error != nil || q.RowsAffected == 0 || eligible != nil {
			return false, q.Error
		}
		ref.UserSubscriptionId = rec.UserSubscriptionId
	}
	changed := false
	var events codingGateEvents
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).First(&sub, ref.UserSubscriptionId).Error; err != nil {
			return err
		}
		var record SubscriptionPreConsumeRecord
		q := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, sub.Id).Limit(1).Find(&record)
		if q.Error != nil {
			return q.Error
		}
		r := CodingPlanReservation{UserSubscriptionId: sub.Id, RequestId: requestId}
		if ref.Id != 0 {
			if err := lockForUpdate(tx).First(&r, ref.Id).Error; err != nil {
				return err
			}
			if r.SettlementPending || eligible != nil && !eligible(&r) {
				return nil
			}
			if r.Status == CodingReservationStatusRefunded {
				events = append(events, "release:"+requestId)
				return nil
			}
		} else if record.Status == "refunded" {
			return nil
		}
		r.Revision++
		e := codingEvent(&sub, &r, "refund", "")
		if r.Status == CodingReservationStatusSettled {
			e.SettledDelta = -r.SettledQuota
			r.SettledQuota = 0
		} else if record.Id != 0 && record.Status != "refunded" {
			e.ReservedDelta = -record.PreConsumed
		} else {
			e.ReservedDelta = -r.ReservedQuota
		}
		if record.Id != 0 {
			if err := tx.Model(&record).Update("status", "refunded").Error; err != nil {
				return err
			}
		}
		if r.Id != 0 {
			r.Status = CodingReservationStatusRefunded
			if err := tx.Save(&r).Error; err != nil {
				return err
			}
		}
		changed = true
		if err := postCodingUsage(tx, &sub, e); err != nil {
			return err
		}
		return events.enqueue(tx, &r, gateReleaseAll, "release:"+requestId, 0)
	})
	if err != nil {
		return false, err
	}
	events.apply()
	return changed, nil
}

const (
	codingPlanReservationStaleSeconds int64 = 2 * 60 * 60
	codingPlanReservationSweepLimit         = 200
)

// SweepStaleCodingPlanReservations 回收长时间停在 reserved 的孤儿 reservation（进程崩溃/重启遗留）。
//
// 超过 olderThanSeconds 未更新的 reserved 记录走与退款相同的单事务路径：回冲月额度预扣、
// 预扣记录与 reservation 置 refunded、释放 5h/周窗口与并发租约；条件判断在事务内对 reservation
// 加锁后复查，避免与迟到的结算/退款并发时误退已结算请求。单条失败记日志继续，返回成功回收条数。
func SweepStaleCodingPlanReservations(olderThanSeconds int64, limit int) (int, error) {
	if DB == nil {
		return 0, nil
	}
	if olderThanSeconds <= 0 {
		olderThanSeconds = codingPlanReservationStaleSeconds
	}
	if limit <= 0 {
		limit = codingPlanReservationSweepLimit
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	var reservations []CodingPlanReservation
	if err := DB.Where("status = ? AND settlement_pending = ? AND updated_at > 0 AND updated_at <= ?", CodingReservationStatusReserved, false, cutoff).
		Order("updated_at asc, id asc").
		Limit(limit).
		Find(&reservations).Error; err != nil {
		return 0, err
	}
	swept := 0
	for i := range reservations {
		requestId := reservations[i].RequestId
		changed, err := refundCodingPlanSubscription(requestId, func(r *CodingPlanReservation) bool {
			return r.Status == CodingReservationStatusReserved && r.UpdatedAt > 0 && r.UpdatedAt <= cutoff
		})
		if err != nil {
			common.SysLog(common.LogText("Coding Plan stale reservation sweep failed for request %s: %s", requestId, err.Error()))
			continue
		}
		if changed {
			swept++
		}
	}
	return swept, nil
}
