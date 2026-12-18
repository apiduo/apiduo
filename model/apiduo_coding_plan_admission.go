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
-- 刷新 2 倍窗口的 TTL，也为重复请求命中的旧键补齐 TTL。
local ttlShort = tonumber(ARGV[3]) * 2
local ttlLong = tonumber(ARGV[4]) * 2
local function refreshWindowTTL()
  redis.call('PEXPIRE', KEYS[1], ttlShort)
  redis.call('PEXPIRE', KEYS[2], ttlShort)
  redis.call('PEXPIRE', KEYS[3], ttlLong)
  redis.call('PEXPIRE', KEYS[4], ttlLong)
end
if redis.call('HEXISTS', KEYS[2], ARGV[1]) == 1 then
  refreshWindowTTL()
  return 'DUPLICATE_REQUEST'
end

local pruneBatch = tonumber(ARGV[7]) or 500

local function prune(zsetKey, hashKey, windowMs)
  local cutoff = now - tonumber(windowMs)
  -- 单次脚本最多清理 pruneBatch 个过期成员，避免高流量订阅的长尾过期成员阻塞 Redis。
  local expired = redis.call('ZRANGEBYSCORE', zsetKey, '-inf', cutoff, 'LIMIT', 0, pruneBatch)
  for _, member in ipairs(expired) do
    redis.call('ZREM', zsetKey, member)
    redis.call('HDEL', hashKey, member)
  end
end

-- 已用额度只统计窗口内（score 为开始时间，score > now - windowMs）的活跃成员，
-- 不依赖过期成员是否已被分批清理，HASH 里尚未来得及清理的残留值不会计入额度。
local function sumActive(zsetKey, hashKey, windowMs)
  local cutoff = now - tonumber(windowMs)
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

prune(KEYS[1], KEYS[2], ARGV[3])
prune(KEYS[3], KEYS[4], ARGV[4])

local used5h = sumActive(KEYS[1], KEYS[2], ARGV[3])
local usedWeek = sumActive(KEYS[3], KEYS[4], ARGV[4])
if used5h + amount > tonumber(ARGV[5]) then
  return 'WINDOW_5H_EXCEEDED'
end
if usedWeek + amount > tonumber(ARGV[6]) then
  return 'WINDOW_WEEK_EXCEEDED'
end

redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('HSET', KEYS[2], ARGV[1], ARGV[2])
redis.call('ZADD', KEYS[3], now, ARGV[1])
redis.call('HSET', KEYS[4], ARGV[1], ARGV[2])
refreshWindowTTL()
return 'OK'
`

// codingPlanAdjustWindowsScript 按结算差额调整两个窗口里该请求的占用。
//
// 结算只修正原 reservation 的用量，不改变归窗（设计稿 §8.19）；成员已过期被清理时返回 MISSING。
// 预扣占用降到 0 及以下时把成员从两个窗口移除，释放窗口额度。
// KEYS 布局同预留脚本，ARGV[1]=requestId, ARGV[2]=delta, 其余参数保留未用。
const codingPlanAdjustWindowsScript = `
local current = redis.call('HGET', KEYS[2], ARGV[1])
if not current then
  return 'MISSING'
end
local nextAmount = tonumber(current) + tonumber(ARGV[2])
if nextAmount <= 0 then
  redis.call('ZREM', KEYS[1], ARGV[1])
  redis.call('HDEL', KEYS[2], ARGV[1])
  redis.call('ZREM', KEYS[3], ARGV[1])
  redis.call('HDEL', KEYS[4], ARGV[1])
else
  local value = string.format('%d', nextAmount)
  redis.call('HSET', KEYS[2], ARGV[1], value)
  redis.call('HSET', KEYS[4], ARGV[1], value)
end
return 'OK'
`

// codingPlanReleaseWindowsScript 释放该请求在两个窗口里的全部占用（退款路径）。
const codingPlanReleaseWindowsScript = `
redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('HDEL', KEYS[2], ARGV[1])
redis.call('ZREM', KEYS[3], ARGV[1])
redis.call('HDEL', KEYS[4], ARGV[1])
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
-- 返回 已用额度、最早/最晚一笔活跃用量的 score（无活跃占用时后两者为 0），
-- 供调用方换算「何时开始释放 / 何时完全清空」。
local function sumActive(zsetKey, quotaKey, cutoff)
  local members = redis.call('ZRANGEBYSCORE', zsetKey, cutoff + 1, '+inf', 'WITHSCORES')
  local total = 0
  local earliest = 0
  local latest = 0
  for i = 1, #members, 2 do
    local value = tonumber(redis.call('HGET', quotaKey, members[i]))
    local score = tonumber(members[i + 1])
    if value and value > 0 then
      total = total + value
      if score then
        if earliest == 0 or score < earliest then earliest = score end
        if score > latest then latest = score end
      end
    end
  end
  return total, earliest, latest
end
local active = redis.call('ZRANGEBYSCORE', KEYS[5], now + 1, '+inf')
local rpmActive = redis.call('ZRANGEBYSCORE', KEYS[6], now - 60000 + 1, '+inf')
local shortUsed, shortEarliest, shortLatest = sumActive(KEYS[1], KEYS[2], now - tonumber(ARGV[1]))
local longUsed, longEarliest, longLatest = sumActive(KEYS[3], KEYS[4], now - tonumber(ARGV[2]))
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
	keys := append(codingPlanWindowKeys(subscriptionId), codingPlanConcurrencyKey(subscriptionId), codingPlanRPMKey(subscriptionId))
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

func codingPlanWindowKeys(subscriptionId int) []string {
	return []string{
		codingPlanWindowShortZSetKey(subscriptionId),
		codingPlanWindowShortQuotaKey(subscriptionId),
		codingPlanWindowLongZSetKey(subscriptionId),
		codingPlanWindowLongQuotaKey(subscriptionId),
	}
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
		codingPlanWindowKeys(subscriptionId),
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
		codingPlanWindowKeys(subscriptionId),
		requestId,
	).Err()
}

func adjustCodingPlanWindows(subscriptionId int, requestId string, delta int64) error {
	if !common.RedisEnabled || common.RDB == nil || delta == 0 {
		return nil
	}
	return common.RDB.Eval(context.Background(),
		codingPlanAdjustWindowsScript,
		codingPlanWindowKeys(subscriptionId),
		requestId, delta,
	).Err()
}

// clearCodingPlanWindows 清空一个订阅两个窗口的全部占用（窗口重置/活动赠送路径）。
//
// 只删窗口键，不碰并发租约与月额度；执行中的请求随后结算/退款时调整脚本对缺失成员返回 MISSING，
// 不会报错。
func clearCodingPlanWindows(subscriptionId int) error {
	if !common.RedisEnabled || common.RDB == nil {
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	if err := common.RDB.Del(context.Background(), codingPlanWindowKeys(subscriptionId)...).Err(); err != nil {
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
		if err := checkCodingPreConsumeReplay(DB, &existing, req); err != nil {
			return nil, err
		}
		if existing.Status == "refunded" {
			return nil, newCodingPlanGateError(codingplan.CodeInvalidQuota, "subscription pre-consume already refunded")
		}
		return codingPlanExistingPreConsumeResult(&existing)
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

func codingPlanExistingPreConsumeResult(record *SubscriptionPreConsumeRecord) (*SubscriptionPreConsumeResult, error) {
	var sub UserSubscription
	if err := DB.Where("id = ?", record.UserSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	return &SubscriptionPreConsumeResult{
		UserSubscriptionId: sub.Id,
		PreConsumed:        record.PreConsumed,
		AmountTotal:        sub.AmountTotal,
		AmountUsedBefore:   sub.AmountUsed,
		AmountUsedAfter:    sub.AmountUsed,
	}, nil
}

// checkCodingPreConsumeReplay 校验同 requestId 的幂等重放是否来自原请求的同一用户、订阅与令牌。
//
// requestId 由服务端生成，正常不会跨请求复用；命中已有记录时必须验证归属，
// 防止记录被跨用户/跨订阅/跨令牌复用时直接返回原请求的预扣结果。
func checkCodingPreConsumeReplay(db *gorm.DB, record *SubscriptionPreConsumeRecord, req CodingPlanAdmissionRequest) error {
	if record.UserId != req.UserId || record.UserSubscriptionId != req.SubscriptionId {
		return newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is already bound to another Coding Plan subscription")
	}
	var reservation CodingPlanReservation
	err := db.Where("request_id = ?", req.RequestId).First(&reservation).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if reservation.UserId != req.UserId || reservation.UserSubscriptionId != req.SubscriptionId || reservation.TokenId != req.TokenId {
		return newCodingPlanGateError(codingplan.CodeInvalidQuota, "request id is already bound to another Coding Plan token")
	}
	return nil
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
			if err := checkCodingPreConsumeReplay(tx, &existing, req); err != nil {
				return err
			}
			if existing.Status == "refunded" {
				return newCodingPlanGateError(codingplan.CodeInvalidQuota, "subscription pre-consume already refunded")
			}
			var sub UserSubscription
			if err := tx.Where("id = ?", existing.UserSubscriptionId).First(&sub).Error; err != nil {
				return err
			}
			result.UserSubscriptionId = sub.Id
			result.PreConsumed = existing.PreConsumed
			result.AmountTotal = sub.AmountTotal
			result.AmountUsedBefore = sub.AmountUsed
			result.AmountUsedAfter = sub.AmountUsed
			duplicate = true
			return nil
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
	if subscriptionId > 0 && adjustWindow {
		if err := adjustCodingPlanWindows(subscriptionId, requestId, delta); err != nil {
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
	updated := false
	err := DB.Transaction(func(tx *gorm.DB) error {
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
		updated = true
		return nil
	})
	if err != nil || !updated {
		return err
	}
	if err := adjustCodingPlanWindows(prev.UserSubscriptionId, requestId, delta); err != nil {
		// Redis 窗口调整失败：按原值条件回滚数据库 reservation，保持 DB 与窗口一致后交给调用方处理。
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
		common.SysLog(common.LogText("Coding Plan window adjust failed for request %s: %s", requestId, err.Error()))
		return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan gate is unavailable")
	}
	return nil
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
