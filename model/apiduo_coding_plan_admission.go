package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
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
	RequestId      string
	UserId         int
	SubscriptionId int
	TokenId        int
	Amount         int64
}

// 两个滚动窗口在 Redis 里的槽位名沿用 short / long：窗口时长按订阅快照动态传入，
// 不再写死 5h 与 7d；短窗（历史 5h 列）与长窗（历史 week 列）的额度列名保持兼容。
func codingPlanWindowShortZSetKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:short:subscription:%d", subscriptionId)
}

func codingPlanWindowShortQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:short:quota:%d", subscriptionId)
}

func codingPlanWindowLongZSetKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:long:subscription:%d", subscriptionId)
}

func codingPlanWindowLongQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:long:quota:%d", subscriptionId)
}

// 每个窗口的已用额度计数器（active 成员额度之和）。窗口准入/看板原本每请求遍历
// 窗口内全部活跃成员逐个 HGET（持续 60 RPM 时 7 天可达 60 万成员，单条 Lua 阻塞
// 整个 Redis），改为计数器 + 增量清理过期成员后每次 O(过期成员数)≈O(1)。
func codingPlanWindowShortUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:short:used:%d", subscriptionId)
}

func codingPlanWindowLongUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:window:long:used:%d", subscriptionId)
}

func codingPlanConcurrencyKey(subscriptionId int) string {
	return fmt.Sprintf("concurrency:v1:subscription:%d", subscriptionId)
}

// 订阅级每分钟请求频控（滑动 60 秒窗口）。成员为 requestId，score 为到达时间（毫秒）。
func codingPlanRPMKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v1:rpm:subscription:%d", subscriptionId)
}

// codingPlanAcquireRPMScript 原子检查并记录一次请求的频控计数。
//
// KEYS: 订阅 rpm zset；ARGV: requestId, limit（每分钟请求上限，<=0 表示不限制）。
// 同一个 requestId 重复进入视为幂等成功（不重复计数也不刷新位置）。
// 返回: {OK, 0} / {RATE_LIMITED, retryAfterSeconds}
const codingPlanAcquireRPMScript = `
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local windowMs = 60000
local cutoff = now - windowMs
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
`

const codingPlanReleaseRPMScript = `
redis.call('ZREM', KEYS[1], ARGV[1])
return 'OK'
`

// codingPlanReserveWindowsScript 原子检查并预占短窗 / 长窗两个滚动窗口。
//
// KEYS: short zset, short hash(requestId→quota), long zset, long hash
// ARGV: requestId, amount, shortWindowMs, longWindowMs, limitShort, limitLong, pruneBatch
// 返回: OK / DUPLICATE_REQUEST / WINDOW_5H_EXCEEDED / WINDOW_WEEK_EXCEEDED / INVALID_AMOUNT
const codingPlanReserveWindowsScript = `
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local amount = tonumber(ARGV[2])
if amount == nil or amount <= 0 then
  return 'INVALID_AMOUNT'
end
local shortWindowMs = tonumber(ARGV[3])
local longWindowMs = tonumber(ARGV[4])
local ttlShort = shortWindowMs * 2
local ttlLong = longWindowMs * 2
local pruneBatch = tonumber(ARGV[7]) or 500
local function refreshWindowTTL()
  redis.call('PEXPIRE', KEYS[1], ttlShort)
  redis.call('PEXPIRE', KEYS[2], ttlShort)
  redis.call('PEXPIRE', KEYS[3], ttlLong)
  redis.call('PEXPIRE', KEYS[4], ttlLong)
  redis.call('PEXPIRE', KEYS[5], ttlShort)
  redis.call('PEXPIRE', KEYS[6], ttlLong)
end
if redis.call('HEXISTS', KEYS[2], ARGV[1]) == 1 then
  refreshWindowTTL()
  return 'DUPLICATE_REQUEST'
end

-- used 计数器的不变量：used == hash 中全部成员（含已过期但尚未清理的残留）额度之和。
-- 计数器缺失（升级后的旧数据被清理后首次访问）时按 hash 重建一次。
local function loadUsed(hashKey, usedKey)
  local raw = redis.call('GET', usedKey)
  if raw then
    return tonumber(raw)
  end
  local all = redis.call('HGETALL', hashKey)
  local total = 0
  for i = 1, #all, 2 do
    local value = tonumber(all[i + 1])
    if value and value > 0 then
      total = total + value
    end
  end
  redis.call('SET', usedKey, total)
  return total
end

-- 清理本窗口已滚出的成员（单次最多 pruneBatch 个，剩余留给后续请求；未清完时计数偏大
-- 是保守方向），并从计数器扣减。每个成员只会在过期时被处理一次，摊销 O(1)。
local function pruneAndSubtract(zsetKey, hashKey, usedKey, windowMs, used)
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
  redis.call('SET', usedKey, used)
  return used
end

-- 本次清理限额之外仍有未清完的过期成员时，它们在 used 里（不变量 kept），
-- 但限额判断只看活跃部分：减去这些残留（通常为空，空查询 O(log N)）。
local function expiredResidue(zsetKey, hashKey, windowMs)
  local cutoff = now - windowMs
  local rest = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff)
  local total = 0
  for _, member in ipairs(rest) do
    local value = tonumber(redis.call('HGET', hashKey, member))
    if value and value > 0 then
      total = total + value
    end
  end
  return total
end
local usedShort = pruneAndSubtract(KEYS[1], KEYS[2], KEYS[5], shortWindowMs, loadUsed(KEYS[2], KEYS[5]))
local usedLong = pruneAndSubtract(KEYS[3], KEYS[4], KEYS[6], longWindowMs, loadUsed(KEYS[4], KEYS[6]))
local activeShort = usedShort - expiredResidue(KEYS[1], KEYS[2], shortWindowMs)
local activeLong = usedLong - expiredResidue(KEYS[3], KEYS[4], longWindowMs)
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
redis.call('SET', KEYS[5], usedShort + amount)
redis.call('SET', KEYS[6], usedLong + amount)
refreshWindowTTL()
return 'OK'
`

// codingPlanAdjustWindowsScript 按结算差额调整两个窗口里该请求的占用。
//
// 结算只修正原 reservation 的用量，不改变归窗（设计稿 §8.19）。
// 两个窗口独立判断成员是否仍存在：短窗比长窗短，长请求执行期间它的短窗成员
// 可能已被滚出（或被 reset 清掉），但长窗成员仍在；此前只在短窗 hash 存在时
// 才调整并把两个窗口写成同一个值，会让有效的长窗永久停留在预扣值直到滚出，
// 且会无视两窗口先前的差异。现在各窗口按各自的当前值加减差额。
// 预扣占用降到 0 及以下时把成员从对应窗口移除，释放窗口额度。
// 两个窗口都不存在（MISSING）时返回 'MISSING'。
// KEYS 布局同预留脚本，ARGV[1]=requestId, ARGV[2]=delta, 其余参数保留未用。
const codingPlanAdjustWindowsScript = `
local delta = tonumber(ARGV[2])
if delta == 0 then
  return 'OK'
end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local shortWindowMs = tonumber(ARGV[3])
local longWindowMs = tonumber(ARGV[4])
local function loadUsed(hashKey, usedKey)
  local raw = redis.call('GET', usedKey)
  if raw then
    return tonumber(raw)
  end
  local all = redis.call('HGETALL', hashKey)
  local total = 0
  for i = 1, #all, 2 do
    local value = tonumber(all[i + 1])
    if value and value > 0 then
      total = total + value
    end
  end
  redis.call('SET', usedKey, total)
  return total
end
-- 按窗口独立调整：已滚出的成员先从计数与集合移除且本次差额不作用于该窗口，
-- 仍活跃的成员按各自当前值加减（短窗与长窗可能因清零/过期而不同步）。
local function adjustWindow(zsetKey, hashKey, usedKey, windowMs)
  local score = redis.call('ZSCORE', zsetKey, ARGV[1])
  local current = redis.call('HGET', hashKey, ARGV[1])
  if not score or not current then
    return false
  end
  local used = loadUsed(hashKey, usedKey)
  local currentN = tonumber(current) or 0
  if tonumber(score) <= now - windowMs then
    used = used - currentN
    if used < 0 then used = 0 end
    redis.call('SET', usedKey, used)
    redis.call('ZREM', zsetKey, ARGV[1])
    redis.call('HDEL', hashKey, ARGV[1])
    return false
  end
  local nextAmount = currentN + delta
  if nextAmount <= 0 then
    used = used - currentN
    if used < 0 then used = 0 end
    redis.call('ZREM', zsetKey, ARGV[1])
    redis.call('HDEL', hashKey, ARGV[1])
  else
    used = used + (nextAmount - currentN)
    redis.call('HSET', hashKey, ARGV[1], string.format('%d', nextAmount))
  end
  redis.call('SET', usedKey, used)
  return true
end
local touchedShort = adjustWindow(KEYS[1], KEYS[2], KEYS[5], shortWindowMs)
local touchedLong = adjustWindow(KEYS[3], KEYS[4], KEYS[6], longWindowMs)
if not touchedShort and not touchedLong then
  return 'MISSING'
end
return 'OK'
`

// codingPlanAdjustWindowsCheckedScript 用于正差额补扣（Reserve / ReserveBeforeSubmit）：
// 与 codingPlanAdjustWindowsScript 同样只调整两个窗口里仍存在的成员，但先把每个窗口
// 的活跃总额与限额比较，超限时不写任何状态。此前补扣直接加差额、不检查窗口上限，
// 图片数量变化或换贵渠道触发补扣后可以超过 5h/周窗口继续提交。
//
// KEYS: short zset, short hash, long zset, long hash
// ARGV: requestId, delta, shortWindowMs, longWindowMs, limitShort, limitLong
// 返回: OK / MISSING / WINDOW_5H_EXCEEDED / WINDOW_WEEK_EXCEEDED / INVALID_DELTA
const codingPlanAdjustWindowsCheckedScript = `
local delta = tonumber(ARGV[2])
if delta == nil or delta <= 0 then
  return 'INVALID_DELTA'
end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local shortWindowMs = tonumber(ARGV[3])
local longWindowMs = tonumber(ARGV[4])
local limitShort = tonumber(ARGV[5])
local limitLong = tonumber(ARGV[6])
local pruneBatch = 500
local function loadUsed(hashKey, usedKey)
  local raw = redis.call('GET', usedKey)
  if raw then
    return tonumber(raw)
  end
  local all = redis.call('HGETALL', hashKey)
  local total = 0
  for i = 1, #all, 2 do
    local value = tonumber(all[i + 1])
    if value and value > 0 then
      total = total + value
    end
  end
  redis.call('SET', usedKey, total)
  return total
end
local function pruneAndSubtract(zsetKey, hashKey, usedKey, windowMs, used)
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
  redis.call('SET', usedKey, used)
  return used
end
local shortScore = redis.call('ZSCORE', KEYS[1], ARGV[1])
local longScore = redis.call('ZSCORE', KEYS[3], ARGV[1])
local shortCurrent = redis.call('HGET', KEYS[2], ARGV[1])
local longCurrent = redis.call('HGET', KEYS[4], ARGV[1])
local shortActive = shortScore and shortCurrent and tonumber(shortScore) > now - shortWindowMs
local longActive = longScore and longCurrent and tonumber(longScore) > now - longWindowMs
if not shortActive and not longActive then
  return 'MISSING'
end
local function expiredResidue(zsetKey, hashKey, windowMs)
  local cutoff = now - windowMs
  local rest = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff)
  local total = 0
  for _, member in ipairs(rest) do
    local value = tonumber(redis.call('HGET', hashKey, member))
    if value and value > 0 then
      total = total + value
    end
  end
  return total
end
local usedShort = pruneAndSubtract(KEYS[1], KEYS[2], KEYS[5], shortWindowMs, loadUsed(KEYS[2], KEYS[5]))
local usedLong = pruneAndSubtract(KEYS[3], KEYS[4], KEYS[6], longWindowMs, loadUsed(KEYS[4], KEYS[6]))
local activeShort = usedShort - expiredResidue(KEYS[1], KEYS[2], shortWindowMs)
local activeLong = usedLong - expiredResidue(KEYS[3], KEYS[4], longWindowMs)
if shortActive and limitShort > 0 and activeShort + delta > limitShort then
  return 'WINDOW_5H_EXCEEDED'
end
if longActive and limitLong > 0 and activeLong + delta > limitLong then
  return 'WINDOW_WEEK_EXCEEDED'
end
if shortActive then
  redis.call('HSET', KEYS[2], ARGV[1], string.format('%d', (tonumber(shortCurrent) or 0) + delta))
  redis.call('SET', KEYS[5], usedShort + delta)
end
if longActive then
  redis.call('HSET', KEYS[4], ARGV[1], string.format('%d', (tonumber(longCurrent) or 0) + delta))
  redis.call('SET', KEYS[6], usedLong + delta)
end
return 'OK'
`

// codingPlanReleaseWindowsScript 释放该请求在两个窗口里的全部占用（退款路径）。
const codingPlanReleaseWindowsScript = `
local function loadUsed(hashKey, usedKey)
  local raw = redis.call('GET', usedKey)
  if raw then
    return tonumber(raw)
  end
  local all = redis.call('HGETALL', hashKey)
  local total = 0
  for i = 1, #all, 2 do
    local value = tonumber(all[i + 1])
    if value and value > 0 then
      total = total + value
    end
  end
  redis.call('SET', usedKey, total)
  return total
end
local function release(zsetKey, hashKey, usedKey)
  local current = redis.call('HGET', hashKey, ARGV[1])
  if current then
    local used = loadUsed(hashKey, usedKey) - (tonumber(current) or 0)
    if used < 0 then
      used = 0
    end
    redis.call('SET', usedKey, used)
  end
  redis.call('ZREM', zsetKey, ARGV[1])
  redis.call('HDEL', hashKey, ARGV[1])
end
release(KEYS[1], KEYS[2], KEYS[5])
release(KEYS[3], KEYS[4], KEYS[6])
return 'OK'
`

// codingPlanAcquireConcurrencyScript 申请订阅级并发租约。
//
// KEYS: 订阅并发 zset；ARGV: requestId, limit, leaseMs。时间取 Redis TIME。
// 同一个 requestId 重复申请视为幂等成功（续租）。
// 返回: OK / CONCURRENCY_EXCEEDED
const codingPlanAcquireConcurrencyScript = `
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
local leaseTtl = tonumber(ARGV[3]) * 4
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then
  redis.call('ZADD', KEYS[1], now + tonumber(ARGV[3]), ARGV[1])
  redis.call('PEXPIRE', KEYS[1], leaseTtl)
  return 'OK'
end
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
  return 'CONCURRENCY_EXCEEDED'
end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[3]), ARGV[1])
redis.call('PEXPIRE', KEYS[1], leaseTtl)
return 'OK'
`

const codingPlanReleaseConcurrencyScript = `
redis.call('ZREM', KEYS[1], ARGV[1])
return 'OK'
`

// codingPlanRenewConcurrencyScript 续租已持有的并发租约：成员不存在时不复活（返回 MISSING），
// 避免与结算/退款并发时把刚释放的槽位又占回去。
//
// KEYS: 订阅并发 zset；ARGV: requestId, leaseMs。时间取 Redis TIME。
const codingPlanRenewConcurrencyScript = `
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
if not redis.call('ZSCORE', KEYS[1], ARGV[1]) then
  return 'MISSING'
end
local leaseMs = tonumber(ARGV[2])
redis.call('ZADD', KEYS[1], now + leaseMs, ARGV[1])
redis.call('PEXPIRE', KEYS[1], leaseMs * 4)
return 'OK'
`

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

const codingPlanGateUsageScript = `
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
    local total = tonumber(raw) or 0
    local expired = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff)
    for _, member in ipairs(expired) do
      local value = tonumber(redis.call('HGET', hashKey, member))
      if value and value > 0 then
        total = total - value
      end
    end
    if total < 0 then
      total = 0
    end
    return total
  end
  -- 旧数据/无计数器：退回遍历活跃成员（与旧实现一致）
  local members = redis.call('ZRANGEBYSCORE', zsetKey, cutoff + 1, '+inf')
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
local shortUsed = activeSum(KEYS[1], KEYS[2], KEYS[5], shortCutoff)
local longUsed = activeSum(KEYS[3], KEYS[4], KEYS[6], longCutoff)
local shortEarliest, shortLatest = activeBounds(KEYS[1], shortCutoff)
local longEarliest, longLatest = activeBounds(KEYS[3], longCutoff)
local active = redis.call('ZRANGEBYSCORE', KEYS[7], now + 1, '+inf')
local rpmActive = redis.call('ZRANGEBYSCORE', KEYS[8], now - 60000 + 1, '+inf')
return {
  shortUsed,
  longUsed,
  #active,
  #rpmActive,
  shortEarliest,
  shortLatest,
  longEarliest,
  longLatest,
}
`

// codingPlanWindowDeadlineAt 把窗口成员的 score（请求开始毫秒）换算成过期后的秒级时间戳。
// 成员在 score + windowMs 及之后不再计入窗口，这里向上取整到秒。
func codingPlanWindowDeadlineAt(scoreMs int64, windowMs int64) int64 {
	if scoreMs <= 0 {
		return 0
	}
	return (scoreMs + windowMs + 999) / 1000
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
	shortSeconds, longSeconds := EffectiveCodingWindowSeconds(shortWindowSeconds, longWindowSeconds)
	keys := append(codingPlanWindowAllKeys(subscriptionId), codingPlanConcurrencyKey(subscriptionId), codingPlanRPMKey(subscriptionId))
	result, err := common.RDB.Eval(context.Background(), codingPlanGateUsageScript, keys, shortSeconds*1000, longSeconds*1000).Result()
	if err != nil {
		return CodingPlanGateUsage{}, err
	}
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

func acquireCodingPlanConcurrency(subscriptionId int, requestId string, limit int) error {
	out, err := common.RDB.Eval(context.Background(),
		codingPlanAcquireConcurrencyScript,
		[]string{codingPlanConcurrencyKey(subscriptionId)},
		requestId, limit, codingPlanConcurrencyLeaseMillis,
	).Result()
	if err != nil {
		common.SysLog(common.LogText("Coding Plan concurrency gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := out.(string)
	switch result {
	case "OK":
		return nil
	case "CONCURRENCY_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeConcurrencyExhausted, "Coding Plan concurrency limit reached")
	default:
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
}

// RenewCodingPlanConcurrencyLease 为执行中的长请求续租订阅级并发租约。
//
// 并发租约默认 15 分钟，执行期心跳按租约的 1/3 间隔续租；仅当成员仍存在时才续，
// 已释放/已过期返回 false（不会重新占槽）。Redis 不可用时返回错误。
func RenewCodingPlanConcurrencyLease(subscriptionId int, requestId string) (bool, error) {
	if subscriptionId <= 0 || strings.TrimSpace(requestId) == "" {
		return false, nil
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return false, err
	}
	out, err := common.RDB.Eval(context.Background(),
		codingPlanRenewConcurrencyScript,
		[]string{codingPlanConcurrencyKey(subscriptionId)},
		requestId, codingPlanConcurrencyLeaseMillis,
	).Result()
	if err != nil {
		return false, err
	}
	switch result, _ := out.(string); result {
	case "OK":
		return true, nil
	case "MISSING":
		return false, nil
	default:
		return false, errors.New("unexpected Coding Plan concurrency renew response")
	}
}

func releaseCodingPlanConcurrency(subscriptionId int, requestId string) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RDB.Eval(context.Background(),
		codingPlanReleaseConcurrencyScript,
		[]string{codingPlanConcurrencyKey(subscriptionId)},
		requestId,
	).Err()
}

// acquireCodingPlanRPM 申请一次每分钟请求频控额度；limit<=0 时不限制（不占 Redis）。
// 超限返回带动态 Retry-After（到最早成员滑出 60 秒窗口的秒数）的 coding_rate_limited（429）。
func acquireCodingPlanRPM(subscriptionId int, requestId string, limit int) error {
	if limit <= 0 {
		return nil
	}
	out, err := common.RDB.Eval(context.Background(),
		codingPlanAcquireRPMScript,
		[]string{codingPlanRPMKey(subscriptionId)},
		requestId, limit,
	).Result()
	if err != nil {
		common.SysLog(common.LogText("Coding Plan rate limit gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	values, ok := out.([]any)
	if !ok || len(values) != 2 {
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := values[0].(string)
	switch result {
	case "OK":
		return nil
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
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RDB.Eval(context.Background(),
		codingPlanReleaseRPMScript,
		[]string{codingPlanRPMKey(subscriptionId)},
		requestId,
	).Err()
}

// releaseCodingPlanFailedAdmission 回滚一次未能完成预扣的准入占用：频控计数、滚动窗口与并发租约。
// 三者都用 ZREM/HDEL 对不存在成员做幂等清理，因此可以统一调用，不必区分失败发生在哪一步。
func releaseCodingPlanFailedAdmission(subscriptionId int, requestId string) {
	if err := releaseCodingPlanRPM(subscriptionId, requestId); err != nil {
		common.SysLog(common.LogText("Coding Plan rate limit release failed for request %s: %s", requestId, err.Error()))
	}
	releaseCodingPlanGateState(subscriptionId, requestId)
}

func reserveCodingPlanWindows(subscriptionId int, requestId string, amount int64, limitShort int64, limitLong int64, shortWindowSeconds int64, longWindowSeconds int64) error {
	shortSeconds, longSeconds := EffectiveCodingWindowSeconds(shortWindowSeconds, longWindowSeconds)
	out, err := common.RDB.Eval(context.Background(),
		codingPlanReserveWindowsScript,
		codingPlanWindowAllKeys(subscriptionId),
		requestId, amount, shortSeconds*1000, longSeconds*1000, limitShort, limitLong, codingPlanWindowPruneBatchLimit,
	).Result()
	if err != nil {
		common.SysLog(common.LogText("Coding Plan window gate failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	result, _ := out.(string)
	switch result {
	case "OK", "DUPLICATE_REQUEST":
		return nil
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

func releaseCodingPlanWindows(subscriptionId int, requestId string) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RDB.Eval(context.Background(),
		codingPlanReleaseWindowsScript,
		codingPlanWindowAllKeys(subscriptionId),
		requestId,
	).Err()
}

func adjustCodingPlanWindows(subscriptionId int, requestId string, delta, shortWindowMs, longWindowMs int64) error {
	if !common.RedisEnabled || common.RDB == nil || delta == 0 {
		return nil
	}
	return common.RDB.Eval(context.Background(),
		codingPlanAdjustWindowsScript,
		codingPlanWindowAllKeys(subscriptionId),
		requestId, delta, shortWindowMs, longWindowMs,
	).Err()
}

func adjustCodingPlanWindowsChecked(subscriptionId int, requestId string, delta int64, shortWindowMs, longWindowMs, limitShort, limitLong int64) error {
	out, err := common.RDB.Eval(context.Background(),
		codingPlanAdjustWindowsCheckedScript,
		codingPlanWindowAllKeys(subscriptionId),
		requestId, delta, shortWindowMs, longWindowMs, limitShort, limitLong,
	).Result()
	if err != nil {
		return err
	}
	switch result, _ := out.(string); result {
	case "OK", "MISSING":
		return nil
	case "WINDOW_5H_EXCEEDED":
		return newCodingPlanGateError(codingplan.Code5hWindowExhausted, "Coding Plan 5h window quota exhausted")
	case "WINDOW_WEEK_EXCEEDED":
		return newCodingPlanGateError(codingplan.CodeWeekWindowExhausted, "Coding Plan weekly window quota exhausted")
	default:
		return errors.New("unexpected Coding Plan window adjust response")
	}
}

// clearCodingPlanWindows 清空一个订阅两个窗口的全部占用（窗口重置/活动赠送路径）。
//
// 只删窗口键，不碰并发租约与月额度；执行中的请求随后结算/退款时调整脚本对缺失成员返回 MISSING，
// 不会报错。
func clearCodingPlanWindows(subscriptionId int) error {
	if !common.RedisEnabled || common.RDB == nil {
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	if err := common.RDB.Del(context.Background(), codingPlanWindowAllKeys(subscriptionId)...).Err(); err != nil {
		common.SysLog(common.LogText("Coding Plan window clear failed for subscription %d: %s", subscriptionId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return nil
}

// releaseCodingPlanGateState 释放一次预扣已占用的并发与窗口状态（best-effort）。
func releaseCodingPlanGateState(subscriptionId int, requestId string) {
	if err := releaseCodingPlanWindows(subscriptionId, requestId); err != nil {
		common.SysLog(common.LogText("Coding Plan window release failed for request %s: %s", requestId, err.Error()))
	}
	if err := releaseCodingPlanConcurrency(subscriptionId, requestId); err != nil {
		common.SysLog(common.LogText("Coding Plan concurrency release failed for request %s: %s", requestId, err.Error()))
	}
}

// PreConsumeCodingPlanSubscription 是 Coding 令牌请求的唯一预扣入口：
// 只作用于令牌绑定的订阅，同时完成订阅级并发、5h/周窗口与月额度预扣。
//
// 与上游 PreConsumeUserSubscription 的差异：
//   - 订阅由调用方指定（令牌绑定），不再按 end_time asc 选用户任意活跃订阅；
//   - 额度不足时返回稳定错误码 coding_monthly_quota_exhausted，而不是笼统的 insufficient。
func PreConsumeCodingPlanSubscription(req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, error) {
	if req.UserId <= 0 || req.SubscriptionId <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	if strings.TrimSpace(req.RequestId) == "" {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is empty")
	}
	if req.Amount <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan quota amount must be greater than 0")
	}
	if err := codingPlanGateRedisReady(); err != nil {
		return nil, err
	}

	// 幂等前置：同一 requestId 已有预扣记录时原样返回，不再占用任何 Redis 状态。
	var existing SubscriptionPreConsumeRecord
	query := DB.Where("request_id = ?", req.RequestId).Limit(1).Find(&existing)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected > 0 {
		return codingPlanExistingPreConsumeResult(DB, &existing, req)
	}

	var sub UserSubscription
	if err := DB.Where("id = ?", req.SubscriptionId).First(&sub).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		return nil, err
	}
	now := GetDBTimestamp()
	if sub.UserId != req.UserId || !sub.CodingEnabled {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
	}
	if sub.Status != "active" || sub.EndTime <= now {
		return nil, newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
	}
	if sub.CodingConcurrencyLimit <= 0 || sub.CodingWindow5hQuota <= 0 || sub.CodingWindowWeekQuota <= 0 {
		return nil, newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan limit configuration is invalid")
	}

	// 1) 每分钟请求频控（limit=0 表示不限制，不触碰 Redis）
	if err := acquireCodingPlanRPM(sub.ID(), req.RequestId, sub.CodingRPMLimit); err != nil {
		return nil, err
	}
	// 2) 订阅级并发租约
	if err := acquireCodingPlanConcurrency(sub.ID(), req.RequestId, sub.CodingConcurrencyLimit); err != nil {
		releaseCodingPlanFailedAdmission(sub.ID(), req.RequestId)
		return nil, err
	}
	// 3) 短窗 / 长窗滚动窗口预留（时长取订阅快照，零值/脏值回落默认 5h / 7d）
	shortSeconds, longSeconds := sub.CodingWindowSeconds()
	if err := reserveCodingPlanWindows(sub.ID(), req.RequestId, req.Amount, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, shortSeconds, longSeconds); err != nil {
		releaseCodingPlanFailedAdmission(sub.ID(), req.RequestId)
		return nil, err
	}
	// 4) 数据库月额度预扣 + reservation 记录
	result, duplicate, err := preConsumeCodingPlanSubscriptionTx(req, now)
	if err != nil {
		releaseCodingPlanFailedAdmission(sub.ID(), req.RequestId)
		return nil, err
	}
	if duplicate {
		// 并发重放同一 requestId：数据库已存在记录，Redis 成员是同一个 requestId，未重复占用。
		return result, nil
	}
	return result, nil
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
func codingPlanAdmissionSeat(tx *gorm.DB, req CodingPlanAdmissionRequest, now int64) (int, error) {
	if req.TokenId <= 0 {
		return 0, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	var token CodingPlanToken
	err := lockForUpdate(tx).Select("seat_id", "status", "expires_at").
		Where("id = ? AND user_id = ? AND user_subscription_id = ?", req.TokenId, req.UserId, req.SubscriptionId).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	if err != nil {
		return 0, err
	}
	switch EffectiveCodingPlanTokenStatus(&token, max(now, common.GetTimestamp())) {
	case CodingPlanTokenStatusRevoked, CodingPlanTokenStatusSuspended:
		return 0, newCodingPlanGateError(codingplan.CodeTokenRevoked, "Coding Plan token has been revoked")
	case CodingPlanTokenStatusExpired:
		return 0, newCodingPlanGateError(codingplan.CodeTokenExpired, "Coding Plan token has expired")
	case CodingPlanTokenStatusActive:
	default:
		return 0, newCodingPlanGateError(codingplan.CodeTokenInvalid, "Invalid Coding Plan token")
	}
	if token.SeatId <= 0 {
		return 0, newCodingPlanGateError(codingplan.CodeSeatDisabled, "Coding Plan seat is unavailable")
	}
	seat, err := lockCodingSeat(tx, req.SubscriptionId, token.SeatId)
	if errors.Is(err, errInvalidCodingSeat) || (err == nil && seat.Status != CodingSeatActive) {
		return 0, newCodingPlanGateError(codingplan.CodeSeatDisabled, "Coding Plan seat is unavailable")
	}
	return token.SeatId, err
}

// preConsumeCodingPlanSubscriptionTx 在数据库事务内完成月额度预扣并写入 reservation 记录。
func preConsumeCodingPlanSubscriptionTx(req CodingPlanAdmissionRequest, now int64) (*SubscriptionPreConsumeResult, bool, error) {
	result := &SubscriptionPreConsumeResult{}
	duplicate := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing SubscriptionPreConsumeRecord
		query := tx.Where("request_id = ?", req.RequestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			var err error
			result, err = codingPlanExistingPreConsumeResult(tx, &existing, req)
			duplicate = true
			return err
		}

		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", req.SubscriptionId).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
			}
			return err
		}
		if sub.UserId != req.UserId || !sub.CodingEnabled {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		if sub.Status != "active" || sub.EndTime <= now {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
		}
		var seatID int
		if sub.CodingTeamSeats > 0 {
			var err error
			seatID, err = codingPlanAdmissionSeat(tx, req, now)
			if err != nil {
				return err
			}
		}
		plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
		if err != nil {
			return err
		}
		if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
			return err
		}
		usedBefore := sub.AmountUsed
		if sub.AmountTotal > 0 {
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
		reservation := &CodingPlanReservation{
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
		newUsed := usedBefore + req.Amount
		if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", newUsed).Error; err != nil {
			return err
		}

		result.UserSubscriptionId = sub.Id
		result.CodingSeatId = reservation.SeatId
		result.PreConsumed = req.Amount
		result.AmountTotal = sub.AmountTotal
		result.AmountUsedBefore = usedBefore
		result.AmountUsedAfter = newUsed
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

// ErrCodingPlanReservationRefunded indicates the pre-consumed quota was already returned.
var ErrCodingPlanReservationRefunded = errors.New("Coding Plan reservation was refunded before settle")

// SettleCodingPlanReservation 结算一次 Coding 预扣：把窗口占用调整到最终用量、更新 reservation 状态并释放并发租约。
//
// 本函数只处理 reservation 与 Redis 状态。已 settled 时只释放租约；
// 已 refunded 时释放租约并返回 ErrCodingPlanReservationRefunded（每次调用都返回，由调用方按预扣额补偿月额度，
// 补偿入账为幂等单次操作，依赖调用方结算成功标记，不在这里预先置 SettledAt）。
func SettleCodingPlanReservation(requestId string, delta int64) error {
	if strings.TrimSpace(requestId) == "" || DB == nil {
		return nil
	}
	var subscriptionId int
	var shortSeconds, longSeconds int64
	adjustWindow := false
	refundedBeforeSettle := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reservation CodingPlanReservation
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).First(&reservation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		subscriptionId = reservation.UserSubscriptionId
		refundedBeforeSettle = reservation.Status == CodingReservationStatusRefunded
		if reservation.Status != CodingReservationStatusReserved {
			return nil
		}
		// 窗口计数器的过期清理需要窗口时长（秒）。
		var sub UserSubscription
		if err := tx.Where("id = ?", reservation.UserSubscriptionId).First(&sub).Error; err == nil {
			shortSeconds, longSeconds = sub.CodingWindowSeconds()
		}
		settledQuota := reservation.ReservedQuota + delta
		if settledQuota < 0 {
			settledQuota = 0
		}
		now := common.GetTimestamp()
		if err := tx.Model(&CodingPlanReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
			"status":        CodingReservationStatusSettled,
			"settled_quota": settledQuota,
			"settled_at":    now,
			"updated_at":    now,
		}).Error; err != nil {
			return err
		}
		adjustWindow = delta != 0
		return nil
	})
	if err != nil {
		return err
	}
	shortSeconds, longSeconds = EffectiveCodingWindowSeconds(shortSeconds, longSeconds)
	if subscriptionId > 0 && adjustWindow {
		if err := adjustCodingPlanWindows(subscriptionId, requestId, delta, shortSeconds*1000, longSeconds*1000); err != nil {
			// 窗口调整失败只记日志：数据库已结算，不能让结算接口返回失败触发重复退款路径。
			common.SysLog(common.LogText("Coding Plan window settle adjust failed for request %s: %s", requestId, err.Error()))
		}
	}
	if subscriptionId > 0 {
		if err := releaseCodingPlanConcurrency(subscriptionId, requestId); err != nil {
			common.SysLog(common.LogText("Coding Plan concurrency release failed for request %s: %s", requestId, err.Error()))
		}
	}
	if refundedBeforeSettle {
		return ErrCodingPlanReservationRefunded
	}
	return nil
}

// AdjustCodingPlanWindowUsage 在请求中途补扣（Reserve / ReserveBeforeSubmit）时同步放大 reservation 与窗口占用。
//
// 补扣成功时 delta 为正；回滚时 delta 为负。只调整仍处于 reserved 状态的记录。
// 数据库行锁 + 条件更新防并发丢失更新；Redis 窗口调整失败时回滚数据库中的 reservation 并返回
// coding_gate_unavailable，避免数据库与窗口占用分叉。
func AdjustCodingPlanWindowUsage(requestId string, delta int64) error {
	if strings.TrimSpace(requestId) == "" || delta == 0 || DB == nil {
		return nil
	}
	var prev CodingPlanReservation
	var newReserved, new5h, newWeek int64
	var prevRecordId int
	var prevRecordPreConsumed, nextRecordPreConsumed int64
	recordUpdated := false
	var shortSeconds, longSeconds, limitShort, limitLong int64
	updated := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		// 锁顺序与退款路径一致（先预扣记录后 reservation），避免与并发退款互锁。
		var record SubscriptionPreConsumeRecord
		recErr := lockForUpdate(tx).Where("request_id = ?", requestId).First(&record).Error
		if recErr != nil && !errors.Is(recErr, gorm.ErrRecordNotFound) {
			return recErr
		}
		var reservation CodingPlanReservation
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).First(&reservation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if reservation.Status != CodingReservationStatusReserved {
			return nil
		}
		prev = reservation
		var sub UserSubscription
		if err := tx.Where("id = ?", reservation.UserSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		shortSeconds, longSeconds = sub.CodingWindowSeconds()
		if delta > 0 {
			limitShort, limitLong = sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota
		}
		newReserved = max(reservation.ReservedQuota+delta, 0)
		new5h = max(reservation.Window5hReserved+delta, 0)
		newWeek = max(reservation.WindowWeekReserved+delta, 0)
		if err := tx.Model(&CodingPlanReservation{}).
			Where("id = ? AND status = ?", reservation.Id, CodingReservationStatusReserved).
			Updates(map[string]any{
				"reserved_quota":       newReserved,
				"window5h_reserved":    new5h,
				"window_week_reserved": newWeek,
				"updated_at":           common.GetTimestamp(),
			}).Error; err != nil {
			return err
		}
		if recErr == nil {
			// 预扣记录同步到补扣后的完整预留：孤儿回收（SweepStaleCodingPlanReservations）
			// 按 record.PreConsumed 回冲月额度，只改 reservation 会让崩溃后少退补扣的部分。
			prevRecordId = record.Id
			prevRecordPreConsumed = record.PreConsumed
			nextRecordPreConsumed = max(record.PreConsumed+delta, 0)
			if err := tx.Model(&SubscriptionPreConsumeRecord{}).
				Where("id = ?", record.Id).
				Update("pre_consumed", nextRecordPreConsumed).Error; err != nil {
				return err
			}
			recordUpdated = true
		}
		updated = true
		return nil
	})
	if err != nil || !updated {
		return err
	}
	var adjustErr error
	if delta > 0 {
		// 正差额（补扣）先检查两窗上限，超限返回对应的 429 语义错误。
		adjustErr = adjustCodingPlanWindowsChecked(prev.UserSubscriptionId, requestId, delta, shortSeconds*1000, longSeconds*1000, limitShort, limitLong)
	} else {
		adjustErr = adjustCodingPlanWindows(prev.UserSubscriptionId, requestId, delta, shortSeconds*1000, longSeconds*1000)
	}
	if adjustErr != nil {
		// Redis 窗口调整失败/超限：按原值条件回滚数据库 reservation 与预扣记录，交给调用方处理。
		rollbackErr := DB.Model(&CodingPlanReservation{}).
			Where("id = ? AND status = ? AND reserved_quota = ? AND window5h_reserved = ? AND window_week_reserved = ?",
				prev.Id, CodingReservationStatusReserved, newReserved, new5h, newWeek).
			Updates(map[string]any{
				"reserved_quota":       prev.ReservedQuota,
				"window5h_reserved":    prev.Window5hReserved,
				"window_week_reserved": prev.WindowWeekReserved,
				"updated_at":           common.GetTimestamp(),
			}).Error
		if rollbackErr != nil {
			common.SysLog(common.LogText("Coding Plan window adjust rollback failed for request %s: %s", requestId, rollbackErr.Error()))
		}
		if recordUpdated {
			if recRollbackErr := DB.Model(&SubscriptionPreConsumeRecord{}).
				Where("id = ? AND pre_consumed = ?", prevRecordId, nextRecordPreConsumed).
				Update("pre_consumed", prevRecordPreConsumed).Error; recRollbackErr != nil {
				common.SysLog(common.LogText("Coding Plan pre-consume record adjust rollback failed for request %s: %s", requestId, recRollbackErr.Error()))
			}
		}
		var gateErr *CodingPlanGateError
		if errors.As(adjustErr, &gateErr) {
			return gateErr
		}
		common.SysLog(common.LogText("Coding Plan window adjust failed for request %s: %s", requestId, adjustErr.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return nil
}

// AdjustCodingPlanMonthlyUsed 记入 Coding 结算的实际用量差额（含孤儿退款补偿）。
//
// 与普通订阅的中间补扣不同，结算差额是把估算修正为真实用量，允许把 amount_used 记到
// amount_total 之上（欠账）：若差额被月额度上限拒绝，reservation 已在同一结算路径里置
// settled，回收任务也不会再处理，这笔真实消耗就被永久丢弃；下一笔请求的预扣会因
// 剩余额度不足被拒，欠账不会继续放大。
func AdjustCodingPlanMonthlyUsed(subscriptionId int, delta int64) error {
	if subscriptionId <= 0 || delta == 0 {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
			return err
		}
		newUsed := max(sub.AmountUsed+delta, 0)
		return tx.Model(&UserSubscription{}).Where("id = ?", subscriptionId).Update("amount_used", newUsed).Error
	})
}

// RefundCodingPlanSubscription 退还一次 Coding 预扣：月额度回冲 + 幂等记录置 refunded +
// reservation 置 refunded + 释放窗口与并发（全部在一个数据库事务内完成，Redis 释放为提交后 best-effort）。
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
	var subscriptionId int
	hasReservation := false
	changed := false
	skipped := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var record SubscriptionPreConsumeRecord
		recErr := lockForUpdate(tx).Where("request_id = ?", requestId).First(&record).Error
		if recErr != nil && !errors.Is(recErr, gorm.ErrRecordNotFound) {
			return recErr
		}
		var reservation CodingPlanReservation
		resErr := lockForUpdate(tx).Where("request_id = ?", requestId).First(&reservation).Error
		if resErr != nil && !errors.Is(resErr, gorm.ErrRecordNotFound) {
			return resErr
		}
		reservationFound := resErr == nil
		if eligible != nil {
			if !reservationFound || !eligible(&reservation) {
				skipped = true
				return nil
			}
		}
		if recErr == nil && record.Status != "refunded" {
			if record.PreConsumed > 0 {
				var sub UserSubscription
				if err := lockForUpdate(tx).Where("id = ?", record.UserSubscriptionId).First(&sub).Error; err != nil {
					return err
				}
				newUsed := sub.AmountUsed - record.PreConsumed
				if newUsed < 0 {
					newUsed = 0
				}
				if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", newUsed).Error; err != nil {
					return err
				}
			}
			record.Status = "refunded"
			if err := tx.Save(&record).Error; err != nil {
				return err
			}
			changed = true
		}
		if !reservationFound {
			return nil
		}
		hasReservation = true
		subscriptionId = reservation.UserSubscriptionId
		if reservation.Status != CodingReservationStatusRefunded {
			if err := tx.Model(&CodingPlanReservation{}).Where("id = ?", reservation.Id).Updates(map[string]any{
				"status":     CodingReservationStatusRefunded,
				"updated_at": common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if skipped {
		return false, nil
	}
	if hasReservation && subscriptionId > 0 {
		if err := releaseCodingPlanWindows(subscriptionId, requestId); err != nil {
			common.SysLog(common.LogText("Coding Plan window refund release failed for request %s: %s", requestId, err.Error()))
		}
		if err := releaseCodingPlanConcurrency(subscriptionId, requestId); err != nil {
			common.SysLog(common.LogText("Coding Plan concurrency refund release failed for request %s: %s", requestId, err.Error()))
		}
	}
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
	if err := DB.Where("status = ? AND updated_at > 0 AND updated_at <= ?", CodingReservationStatusReserved, cutoff).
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
