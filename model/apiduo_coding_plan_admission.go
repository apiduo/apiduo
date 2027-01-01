package model

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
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
//   - 频控、并发租约与双窗信用在 Redis 内原子检查与写入，时间统一取 Redis TIME；
//   - 月额度与幂等记录仍在数据库事务里完成（SubscriptionPreConsumeRecord + UserSubscription.AmountUsed），
//     并写入 CodingPlanReservation 作为窗口预留与结算/退款的关联记录；
//   - 任一步失败都会释放前面已占用的状态；Redis 不可用时 fail closed 返回 503 语义的 coding_gate_unavailable。
//
// 预扣只作用于令牌绑定的那一个订阅（不是「用户任意活跃订阅」），普通订阅与 Coding 订阅互不串扣。

const (
	codingPlanConcurrencyLeaseMillis int64 = 15 * 60 * 1000
	codingPlanWindowPruneBatchLimit        = 500
	codingPlanWindowResidueScanLimit       = 500
	codingPlanWindowCounterLimit           = 20000
	// 维护脚本单次每窗最多清理两千桶。
	codingGatePruneBatch = 2000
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
	return fmt.Sprintf("coding:v4:window:short:subscription:%d", subscriptionId)
}

func codingPlanWindowShortQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v4:window:short:quota:%d", subscriptionId)
}

func codingPlanWindowLongZSetKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v4:window:long:subscription:%d", subscriptionId)
}

func codingPlanWindowLongQuotaKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v4:window:long:quota:%d", subscriptionId)
}

func codingWindowBucket(reservedAt int64) int64 { return reservedAt / 60 }
func codingWindowCenter(bucket int64) int64     { return bucket*60000 + 30000 }

// 第一只中心严格晚于 cutoff 的桶，从该分钟的第 0 秒开始读。
func codingWindowFirstSecond(cutoff int64) int64 { return (cutoff + 30000) / 60000 * 60 }

func codingPlanInflightQuotaKey(sid int) string {
	return fmt.Sprintf("coding:v4:window:inflight:quota:%d", sid)
}
func codingPlanInflightExpireKey(sid int) string {
	return fmt.Sprintf("coding:v4:window:inflight:expire:%d", sid)
}
func codingPlanWindowZeroKey(sid int) string  { return fmt.Sprintf("coding:v4:window:zero:%d", sid) }
func codingPlanWindowFloorKey(sid int) string { return codingPlanGateHoldKey(sid) + ":snapshot" }

func codingGateAppliedKey(sid int) string { return codingPlanGateHoldKey(sid) + ":applied" }

func codingPlanWindowShortUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v4:window:short:used:%d", subscriptionId)
}

func codingPlanWindowLongUsedKey(subscriptionId int) string {
	return fmt.Sprintf("coding:v4:window:long:used:%d", subscriptionId)
}

func codingPlanConcurrencyKey(subscriptionId int) string {
	return fmt.Sprintf("concurrency:v2:subscription:%d", subscriptionId)
}

func codingPlanSeatConcurrencyKey(subscriptionId, seatID int) string {
	return fmt.Sprintf("concurrency:v2:subscription:%d:seat:%d", subscriptionId, seatID)
}

func codingPlanGateReadyKey() string {
	return "coding:v4:gate:ready"
}

// 大规模重建后按全局节流触发 MEMORY PURGE，尽快把已释放大键的脏页归还给 OS。
func codingPlanGatePurgeKey() string {
	return "coding:v4:gate:purge"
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
const codingRPMLua = `
local function acquireRPM(KEYS,ARGV,now)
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
end
`

var codingPlanAcquireRPMScript = redis.NewScript(codingRPMLua + `
if redis.call('EXISTS', KEYS[2]) == 0 then return {'GATE_RECOVERING', 0} end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
return acquireRPM(KEYS,ARGV,now)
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

// KEYS[1..9] 见 codingPlanWindowAllKeys。used 含尚未物理剪枝的桶及信用。
// 信用的逻辑寿命为 15 分钟，索引至少与计数器同寿命，防止先丢金额再也无法扣回。
const codingPlanInflightMillis = 15 * 60 * 1000

var codingWindowCounters = fmt.Sprintf(`
local counterLimit, residueLimit, pruneLimit, maintenanceLimit, creditTTL = %d, %d, %d, %d, %d
local clock = redis.call('TIME')
local now = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000)
local inflight, expiry, zero = KEYS[7], KEYS[8], KEYS[9]
local function window(i, ms)
  return {z=KEYS[2*i-1], h=KEYS[2*i], used=KEYS[4+i], cutoff=now-ms, ttl=ms+math.min(ms,86400000)}
end
local function unpackBucket(value)
  if not value then return nil end
  local amount,rev=string.match(value,'^([0-9]+):([0-9]+)$')
  if not rev or (#rev>1 and string.sub(rev,1,1)=='0') then return nil end
  return tonumber(amount),rev
end
local function creditAmount(member, amount, short)
  if short and #member == 13 then return 0 end
  if not amount then return 0 end
  return tonumber(string.match(amount,'^%%d+')) or 0
end
local function creditSum(short)
  if redis.call('HLEN', inflight) > counterLimit then return nil end
  local fields = redis.call('HGETALL', inflight)
  local total = 0
  for i=1,#fields,2 do total = total + creditAmount(fields[i], fields[i+1], short) end
  return total
end
local function load(w, short)
  local raw = redis.call('GET',w.used)
  if raw then
    w.total=tonumber(raw)
    if not w.total or w.total<0 then return nil end
    return w.total
  end
  local fields=redis.call('HLEN',w.h)
  if fields>counterLimit or fields~=redis.call('ZCARD',w.z) then return nil end
  local total = creditSum(short)
  if not total then return nil end
  for _,value in ipairs(redis.call('HVALS',w.h)) do
    local amount=unpackBucket(value)
    if not amount then return nil end
    total=total+amount
  end
  w.total = total
  w.missing = true
  return total
end
local function store(w, refresh)
  local ttl = w.ttl
  if refresh then
    redis.call('PEXPIRE',w.z,ttl)
    redis.call('PEXPIRE',w.h,ttl)
  else
    ttl = redis.call('PTTL',w.h)
    if ttl < 0 then ttl=redis.call('PTTL',w.z) end
    if ttl < 0 then ttl=redis.call('PTTL',w.used) end
    if ttl < 0 then ttl=60000 end
  end
  redis.call('SET',w.used,math.max(0,w.total),'PX',math.max(1,ttl))
end
local function removeCredit(a,b,id)
  local amount = redis.call('HGET',inflight,id)
  if amount then
    a.total = a.total-creditAmount(id,amount,true)
    b.total = b.total-creditAmount(id,amount,false)
    redis.call('HDEL',inflight,id)
  end
  redis.call('ZREM',expiry,id)
  return amount
end
local function clearCredit(a,b,id)
  if id == '' then return false end
  return removeCredit(a,b,id) or removeCredit(a,b,'L'..id)
end
local function expired(key,cutoff,limit)
  return redis.call('ZRANGEBYSCORE',key,'-inf',cutoff,'LIMIT',0,limit)
end
local function readExpired(w,limit)
  local ids=expired(w.z,w.cutoff,limit)
  w.old=ids
  w.values={}
  for i=1,#ids,500 do
    local values=redis.call('HMGET',w.h,unpack(ids,i,math.min(i+499,#ids)))
    for _,raw in ipairs(values) do
      local value=unpackBucket(raw)
      if not value then return false end
      w.values[#w.values+1]=value
    end
  end
  return true
end
local function prune(w,batch)
  if w.drop then
    redis.call('UNLINK',w.z,w.h)
    return w.total
  end
  local count=math.min(batch,#w.old)
  if count>0 then
    redis.call('ZREM',w.z,unpack(w.old,1,count))
    redis.call('HDEL',w.h,unpack(w.old,1,count))
  end
  local residue=0
  for i,value in ipairs(w.values) do
    if i<=count then w.total=w.total-value else residue=residue+value end
  end
  return w.total-residue
end
local function pruneCredits(a,b,ids,batch)
  for _,id in ipairs(ids) do removeCredit(a,b,id) end
  local tombs=expired(zero,b.cutoff,batch)
  if #tombs>0 then redis.call('ZREM',zero,unpack(tombs)) end
  return #ids
end
`, codingPlanWindowCounterLimit, codingPlanWindowResidueScanLimit, codingPlanWindowPruneBatchLimit, codingGatePruneBatch, codingPlanInflightMillis)

// ARGV: 两窗毫秒、批量、hold owner、可选的过期信用清理确认。小计数器可原地恢复，永久 TTL 交由深查判损。
var codingPlanPruneWindowsScript = redis.NewScript(codingWindowCounters + `
if redis.call('GET',KEYS[10]) ~= ARGV[4] then return redis.error_reply('gate hold expired') end
local a,b = window(1,ARGV[1]),window(2,ARGV[2])
if not load(a,true) or not load(b,false) then return 'COUNTER_MISSING' end
local batch = math.max(1,math.min(maintenanceLimit,tonumber(ARGV[3])))
local credits=expired(expiry,now,batch)
if #credits>0 and not ARGV[5] then return 'CREDIT_EXPIRED' end
if not readExpired(a,batch) or not readExpired(b,batch) then return 'COUNTER_MISSING' end
prune(a,batch)
prune(b,batch)
local n = pruneCredits(a,b,credits,batch)
for _,w in ipairs({a,b}) do
  if #w.old+n>0 or (w.missing and w.total>0) then store(w,false) end
end
return {now,#a.old+#b.old+n,a.total,b.total,
  redis.call('ZCOUNT',a.z,'-inf',a.cutoff),redis.call('ZCOUNT',b.z,'-inf',b.cutoff)+redis.call('ZCOUNT',expiry,'-inf',now)+redis.call('ZCOUNT',zero,'-inf',b.cutoff)}
`)

// ARGV: 信用标识、金额、两窗时长与限额、桶中心、需已存在的桶（正调）、可选的过期信用清理确认。
// 短窗已滚出的正调只预占长窗，L 前缀与固定 12 字符的普通信用互斥。
const codingReserveLua = `
local function reserveWindows(confirmed,attempt)
  local a,b = window(1,ARGV[3]),window(2,ARGV[4])
  local id,amount,center,bucket = ARGV[1],tonumber(ARGV[2]),tonumber(ARGV[7]),ARGV[8]
  if not amount or amount<=0 then return 'INVALID_AMOUNT' end
  if center<=b.cutoff then return 'EXPIRED' end
  for _,w in ipairs({a,b}) do
    if bucket~='' and center>w.cutoff and
      (tonumber(redis.call('ZSCORE',w.z,bucket))~=center or not unpackBucket(redis.call('HGET',w.h,bucket))) then
      return 'MISSING_ACTIVE'
    end
    local n=redis.call('ZCOUNT',w.z,'-inf',w.cutoff)
    if n>pruneLimit+residueLimit and n==redis.call('ZCARD',w.z) and n==redis.call('HLEN',w.h) then
      w.drop=true
      w.old={}
      w.total=creditSum(w==a)
      if not w.total then return 'COUNTER_MISSING' end
    elseif n>counterLimit then
      return 'RESIDUE_BACKLOG'
    else
      if not load(w,w==a) then return 'COUNTER_MISSING' end
      if n>pruneLimit+residueLimit then
        if not readExpired(w,maintenanceLimit) then return 'COUNTER_MISSING' end
        prune(w,maintenanceLimit)
        store(w,false)
        return 'PRUNE_MORE'
      end
      if n>0 then
        if not readExpired(w,n) then return 'COUNTER_MISSING' end
      else
        w.old,w.values={},{}
      end
    end
  end
  local credits=expired(expiry,now,pruneLimit)
  if #credits>0 and not confirmed then return 'CREDIT_EXPIRED' end
  local removed=pruneCredits(a,b,credits,pruneLimit)
  local short,long=prune(a,pruneLimit),prune(b,pruneLimit)
  -- 短窗配额等于长窗配额（或大于 0 不成立）表示豁免独立短窗限制，仅由长窗约束。
  local shortLimit,longLimit=tonumber(ARGV[5]) or 0,tonumber(ARGV[6]) or 0
  local result='OK_ADDED'
  if removed==pruneLimit and redis.call('ZCOUNT',expiry,'-inf',now)>0 then
    result='RESIDUE_BACKLOG'
  elseif not attempt and (redis.call('HEXISTS',inflight,id)==1 or redis.call('HEXISTS',inflight,'L'..id)==1) then
    result='DUPLICATE_REQUEST'
  elseif center>a.cutoff and shortLimit>0 and shortLimit<longLimit and short+amount>shortLimit then
    result='WINDOW_5H_EXCEEDED'
  elseif long+amount>tonumber(ARGV[6]) then
    result='WINDOW_WEEK_EXCEEDED'
  else
    if center>a.cutoff then a.total=a.total+amount else id='L'..id end
    b.total=b.total+amount
    redis.call('HSET',inflight,id,attempt and ARGV[2]..':'..attempt or ARGV[2])
    redis.call('ZADD',expiry,now+creditTTL,id)
  end
  local refresh=result=='OK_ADDED' or result=='DUPLICATE_REQUEST'
  if refresh then
    local ttl=math.max(b.ttl,creditTTL*2)
    redis.call('PEXPIRE',inflight,ttl)
    redis.call('PEXPIRE',expiry,ttl)
  end
  for _,w in ipairs({a,b}) do
    if refresh or w.drop or w.missing or removed+#w.old>0 or redis.call('PTTL',w.used)==-1 then store(w,refresh) end
  end
  return result
end
`

// applied=连续版本:最新正额桶中心。到期或确实为空时无需窗口键，缺版本不能用零金额补齐。
const codingGateFreshnessLua = `
local function windowsPresent(latest,shortMs,longMs)
  if latest>now-shortMs then return redis.call('EXISTS',KEYS[1],KEYS[2],KEYS[3],KEYS[4])==4 end
  if latest>now-longMs then return redis.call('EXISTS',KEYS[3],KEYS[4])==2 end
  return true
end
local function windowLost(latest,shortMs,longMs)
  return (latest>now-shortMs and redis.call('EXISTS',KEYS[1],KEYS[2],KEYS[5])==0) or
         (latest>now-longMs and redis.call('EXISTS',KEYS[3],KEYS[4],KEYS[6])==0)
end
local function gateStatus(epoch,gen,rev,legacy)
  local state=redis.call('MGET',KEYS[11],KEYS[12],KEYS[13])
  if not state[1] or state[1]~=epoch then return 'GATE_RECOVERING' end
  if redis.call('EXISTS',KEYS[10])==1 then return 'REBUILDING' end
  if (not state[3] and (rev~='0' or legacy=='1')) or state[3]=='lost' then return 'LOST_WINDOW' end
  if (state[2] or '0')~=gen then return rev=='0' and 'STALE_GATE' or 'LOST_WINDOW' end
  local applied,latest=string.match(state[3] or '0:0','^(%d+):(%d+)$')
  if applied~=rev then return 'STALE_GATE' end
  if not windowsPresent(tonumber(latest),ARGV[3],ARGV[4]) then
    if windowLost(tonumber(latest),ARGV[3],ARGV[4]) then return 'LOST_WINDOW' end
    return 'MISSING_ACTIVE'
  end
end
local function priorCredit(attempt)
  local id=ARGV[1]
  local pair=redis.call('HMGET',inflight,id,'L'..id)
  local value=pair[1] or pair[2]
  if not value then return end
  local deadline=redis.call('ZSCORE',expiry,pair[1] and id or 'L'..id)
  if deadline and tonumber(deadline)<=now then return end
  if value==ARGV[2]..':'..attempt then return 'OK_ADDED' end
  return 'DUPLICATE_REQUEST'
end
`

var codingPlanReserveWindowsScript = redis.NewScript(codingWindowCounters + codingReserveLua + codingGateFreshnessLua + `
local status=gateStatus(ARGV[9],ARGV[10],ARGV[11],ARGV[13])
if status then return status end
if ARGV[12]~='' then
  local prior=priorCredit(ARGV[12])
  if prior then return prior end
  return reserveWindows(ARGV[14],ARGV[12])
end
return reserveWindows(ARGV[14])
`)

// KEYS[14..17]：RPM、v1 RPM、订阅租约、席位租约。ARGV[13..19]：epoch、代际、版本、尝试标识、两层在途数、旧记录。
var codingPlanAdmissionScript = redis.NewScript(codingWindowCounters + codingRPMLua + codingConcurrencyLua + codingReserveLua + codingGateFreshnessLua + `
local prior=priorCredit(ARGV[16])
local status=gateStatus(ARGV[13],ARGV[14],ARGV[15],ARGV[19])
if status then return {status,prior=='OK_ADDED' and 1 or 0} end
if prior then return {prior,prior=='OK_ADDED' and 1 or 0} end
if (tonumber(ARGV[17])>0 and redis.call('ZCOUNT',KEYS[16],now+1,'+inf')<tonumber(ARGV[17])) or
   (tonumber(ARGV[18])>0 and redis.call('ZCOUNT',KEYS[17],now+1,'+inf')<tonumber(ARGV[18])) then
  return {'MISSING_ACTIVE',0}
end
local rpm = tonumber(ARGV[9])
if rpm > 0 then
  local r=acquireRPM({KEYS[14],KEYS[11],KEYS[15]},{ARGV[1],rpm},now)
  if r[1]~='OK' then return r end
end
local result=acquireConcurrency({KEYS[16],KEYS[17]},{ARGV[1],ARGV[10],ARGV[11],ARGV[12]},now)
if result~='OK' then
  if rpm>0 then redis.call('ZREM',KEYS[14],ARGV[1]) end
  return {result,0}
end
if tonumber(ARGV[2])==0 then return {'OK_ADDED',1} end
return {reserveWindows(nil,ARGV[16]),1}
`)

// 失败信用只由本次尝试释放。可选的后续 KEYS 是要同时释放的两层租约。
var codingPlanReleaseInflightScript = redis.NewScript(codingWindowCounters + `
if redis.call('EXISTS',KEYS[10])==1 then return redis.error_reply('REBUILDING') end
local a,b=window(1,0),window(2,0)
if not load(a,true) or not load(b,false) then return 'COUNTER_MISSING' end
if ARGV[3] and ARGV[3]~='' then
  local pair=redis.call('HMGET',inflight,ARGV[1],'L'..ARGV[1])
  local value=pair[1] or pair[2]
  if not value or value~=ARGV[3] then return 'OK' end
end
if clearCredit(a,b,ARGV[1]) then store(a,false);store(b,false) end
for i=11,#KEYS do redis.call('ZREM',KEYS[i],ARGV[2]) end
return 'OK'
`)

// 两窗共享同一权威金额。零额墓碑单列在按中心排序的 ZSET，不污染正额桶的 HLEN。
// KEYS 后缀: hold、ready、generation、重建下界、连续版本、可选租约。
// ARGV: 桶、中心、版本、金额、代际、两窗时长、待清信用、租约成员、验证数、前一版本。
var codingPlanSyncWindowScript = redis.NewScript(codingWindowCounters + codingGateFreshnessLua + `
if redis.call('EXISTS',KEYS[10])==1 then return redis.error_reply('REBUILDING') end
-- 只有已提交的 release_all 携带非验证租约。窗口失败保留事件，重试 ZREM 幂等。
if ARGV[10]=='0' then
  for i=15,#KEYS do redis.call('ZREM',KEYS[i],ARGV[9]) end
end
local state=redis.call('MGET',KEYS[11],KEYS[12],KEYS[13],KEYS[14])
if not state[1] then return redis.error_reply('GATE_RECOVERING') end
local bucket,center,rev,amount=ARGV[1],tonumber(ARGV[2]),ARGV[3],tonumber(ARGV[4])
local gen=state[2] or '0'
if tonumber(gen)<tonumber(ARGV[5]) then return redis.error_reply('GATE_RECOVERING') end
local function newer(previous)
  return not previous or #rev>#previous or (#rev==#previous and rev>previous)
end
if gen==ARGV[5] then
  local a,b=window(1,ARGV[6]),window(2,ARGV[7])
  if not load(a,true) or not load(b,false) then return 'COUNTER_MISSING' end
  local tomb=redis.call('ZRANGEBYSCORE',zero,center,center,'LIMIT',0,1)[1]
  local prior,latest=string.match(state[4] or '0:0','^(%d+):(%d+)$')
  local advance=prior==ARGV[11]
  local pureGap = advance == false and prior ~= nil and windowsPresent(tonumber(latest),ARGV[6],ARGV[7])
  if prior and not windowsPresent(tonumber(latest),ARGV[6],ARGV[7]) then
    -- 迟到事件只修复一个桶，不能让缺失的整窗重新变得可信。
    if windowLost(tonumber(latest),ARGV[6],ARGV[7]) then redis.call('SET',KEYS[14],'lost') end
    advance=false
  end
  local apply=newer(state[3]) and (not tomb or newer(string.match(tomb,':(%d+)$')))
  for _,w in ipairs({a,b}) do
    local raw=redis.call('HGET',w.h,bucket)
    local previous
    w.old,previous=unpackBucket(raw)
    if raw and not previous then return 'MISSING_ACTIVE' end
    -- 同一桶的两个副本共享版本，任一侧已更新都不能由旧事件补回另一侧。
    apply=apply and newer(previous)
  end
  local cleared=clearCredit(a,b,ARGV[8])
  local changed=false
  for _,w in ipairs({a,b}) do
    local old=w.old
    if apply and (center>w.cutoff or old) then
      w.total=w.total-(old or 0)
      if center>w.cutoff and amount>0 then
        redis.call('ZADD',w.z,center,bucket)
        redis.call('HSET',w.h,bucket,ARGV[4]..':'..rev)
        w.total=w.total+amount
      else
        redis.call('ZREM',w.z,bucket)
        redis.call('HDEL',w.h,bucket)
      end
      if w==b then changed=true end
      store(w,true)
    elseif cleared or (w.missing and w.total>0) then
      store(w,false)
    end
  end
  if changed then
    if tomb then redis.call('ZREM',zero,tomb) end
    if amount==0 and center>b.cutoff then
      redis.call('ZADD',zero,center,bucket..':'..rev)
      redis.call('PEXPIRE',zero,b.ttl)
    end
    if redis.call('EXISTS',inflight)==1 then
      local ttl=math.max(b.ttl,creditTTL*2)
      redis.call('PEXPIRE',inflight,ttl)
      redis.call('PEXPIRE',expiry,ttl)
    end
  end
  if advance then
    local last=redis.call('ZREVRANGE',b.z,0,0,'WITHSCORES')[2] or '0'
    redis.call('SET',KEYS[14],rev..':'..last)
  elseif pureGap and not tomb then
    local ahead = (#rev > #prior) or (#rev == #prior and rev > prior)
    if ahead then
      return 'SKIPPED_ORDER'
    end
  end
end
if tonumber(ARGV[10])>0 then
  for i=15,#KEYS do
    if not redis.call('ZSCORE',KEYS[i],ARGV[9]) then return 'LEASE_MISSING' end
  end
end
return 'OK'
`)

// 已准入的请求可以在降限后续租，缺失的席位成员仅在有空位时补入。
const codingConcurrencyLua = `
local function acquireConcurrency(KEYS,ARGV,now)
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
end
`

var codingPlanAcquireConcurrencyScript = redis.NewScript(codingConcurrencyLua + `
if redis.call('EXISTS', KEYS[4]) == 0 then return 'GATE_RECOVERING' end
if redis.call('EXISTS', KEYS[3]) == 1 then return 'REBUILDING' end
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
return acquireConcurrency(KEYS,ARGV,now)
`)

// 无窗口变化的提交（免费准入、等额结算、迟到结算）也占一个 DB 版本。
var codingPlanReleaseConcurrencyScript = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==1 then return redis.error_reply('REBUILDING') end
for i = 3, #KEYS do redis.call('ZREM', KEYS[i], ARGV[1]) end
local rev,latest=string.match(redis.call('GET',KEYS[2]) or '0:0','^(%d+):(%d+)$')
if ARGV[2] and rev==ARGV[2] then redis.call('SET',KEYS[2],ARGV[3]..':'..latest) end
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

var codingPlanGateUsageScript = redis.NewScript(codingWindowCounters + `
if redis.call('EXISTS',KEYS[12])==0 then return redis.error_reply('GATE_RECOVERING') end
local credits=expired(expiry,now,counterLimit+1)
if #credits>counterLimit then return redis.error_reply('RESIDUE_BACKLOG') end
local function activeSum(w,short)
  local raw=redis.call('GET',w.used)
  local total=tonumber(raw)
  if raw and (not total or total<0) then return nil,'COUNTER_MISSING' end
  local old=redis.call('ZCOUNT',w.z,'-inf',w.cutoff)
  if not total or old>0 then
    local count=redis.call('ZCARD',w.z)
    if old>0 and old==count then
      if count~=redis.call('HLEN',w.h) then return nil,'COUNTER_MISSING' end
      total=creditSum(short)
      if not total then return nil,'COUNTER_MISSING' end
    elseif not total then
      if not load(w,short) then return nil,'COUNTER_MISSING' end
      total=w.total
    end
    if old~=count then
      if old>counterLimit then return nil,'RESIDUE_BACKLOG' end
      if old>0 then
        if not readExpired(w,old) then return nil,'COUNTER_MISSING' end
        for _,value in ipairs(w.values) do total=total-value end
      end
    end
  end
  for _,id in ipairs(credits) do total=total-creditAmount(id,redis.call('HGET',inflight,id),short) end
  return math.max(0,total)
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
local shortUsed, shortError = activeSum(window(1,ARGV[1]),true)
if shortError then return redis.error_reply(shortError) end
local longUsed, longError = activeSum(window(2,ARGV[2]),false)
if longError then return redis.error_reply(longError) end
local shortEarliest, shortLatest = activeBounds(KEYS[1], shortCutoff)
local longEarliest, longLatest = activeBounds(KEYS[3], longCutoff)
local active = redis.call('ZCOUNT', KEYS[10], now + 1, '+inf')
local rpmActive = redis.call('ZCOUNT', KEYS[11], now - 60000 + 1, '+inf')
              + redis.call('ZCOUNT', KEYS[13], now - 60000 + 1, '+inf')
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

// codingPlanWindowDeadlineAt 把窗口成员的 score（桶中心毫秒）换算成过期后的秒级时间戳。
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

// codingPlanWindowAllKeys 按短/长窗 ZSET、quota，两个 used，信用 HASH、过期 ZSET、共享零值墓碑排列。
func codingPlanWindowAllKeys(subscriptionId int) []string {
	return append(codingPlanWindowKeys(subscriptionId),
		codingPlanWindowShortUsedKey(subscriptionId),
		codingPlanWindowLongUsedKey(subscriptionId),
		codingPlanInflightQuotaKey(subscriptionId), codingPlanInflightExpireKey(subscriptionId),
		codingPlanWindowZeroKey(subscriptionId),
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
	return codingConcurrencyResult(result)
}

func codingConcurrencyResult(result string) error {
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
	return RenewCodingPlanExecutionLease(subscriptionId, seatID, requestId, true)
}

// 首次准入未占席位时，PARTIAL 表示仅续订阅成功。重建补上的成员会随下一次心跳一起续期。
func RenewCodingPlanExecutionLease(subscriptionId, seatID int, requestId string, seatRequired bool) (bool, error) {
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
	case "PARTIAL":
		return !seatRequired, nil
	case "MISSING":
		return false, nil
	default:
		return false, errors.New("unexpected Coding Plan concurrency renew response")
	}
}

func releaseCodingPlanConcurrency(subscriptionId, seatID int, requestId string) error {
	return releaseCodingPlanConcurrencyContext(context.Background(), subscriptionId, seatID, requestId)
}

func releaseCodingPlanConcurrencyContext(ctx context.Context, subscriptionId, seatID int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	return codingGateCompensationResult(codingPlanReleaseConcurrencyScript.Run(ctx, common.RDB,
		append([]string{codingPlanGateHoldKey(subscriptionId), codingGateAppliedKey(subscriptionId)}, codingPlanConcurrencyKeys(subscriptionId, seatID)...),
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
	return codingRPMResult(values)
}

func codingRPMResult(values []any) error {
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
	return releaseCodingPlanRPMContext(context.Background(), subscriptionId, requestId)
}

func releaseCodingPlanRPMContext(ctx context.Context, subscriptionId int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	return codingPlanReleaseRPMScript.Run(ctx, common.RDB,
		[]string{codingPlanRPMKey(subscriptionId)},
		codingGateMember(requestId),
	).Err()
}

func releaseCodingPlanFailedAdmission(subscriptionId, seatID int, requestId string) {
	event := CodingPlanGateCompensation{EventKey: "failed:" + common.GetUUID(), UserSubscriptionId: subscriptionId, SeatId: seatID, RequestId: requestId, Kind: gateFailedAdmission}
	if err := event.apply(); err == nil {
		return
	}
	if err := EnqueueCodingPlanGateCompensation(DB, &event); err != nil {
		common.SysLog(common.LogText("Coding Plan admission cleanup enqueue failed for request %s: %s", requestId, err.Error()))
	}
}

// 信用过期只说明 Redis 预占超时。若提交事件还未落到 Redis，先重建，不能直接放行。
func pendingCodingWindowCredit(db *gorm.DB, sid int) (bool, error) {
	var pending CodingPlanGateCompensation
	q := db.Select("id").Where("user_subscription_id = ? AND resolved_at = 0 AND kind = ? AND credit_member <> ''", sid, gateSyncWindow).Limit(1).Find(&pending)
	return q.RowsAffected > 0, q.Error
}

var (
	errCodingIntentPending   = errors.New("Coding Plan positive settlement pending")
	errCodingGateSyncPending = errors.New("Coding Plan window sync pending")
	errCodingGateLostWindow  = errors.New("Coding Plan window lost")
)

type codingGateAdmissionState struct {
	Epoch                  string
	Now                    int64
	Increasing             bool
	Pending                int
	Legacy                 bool
	Reserved, SeatReserved int64
}

// 必须在锁住订阅后读。时钟、epoch、未确认窗口事件和在途数共享一次往返。
func (sub *UserSubscription) admissionState(tx *gorm.DB, lease codingPlanAdmissionLease) (codingGateAdmissionState, error) {
	var state codingGateAdmissionState
	clock := "UNIX_TIMESTAMP()"
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		clock = "EXTRACT(EPOCH FROM NOW())::bigint"
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		clock = "CAST(strftime('%s','now') AS INTEGER)"
	}
	pending := pendingCodingWindowEvents(tx, sub.Id).Select("CASE WHEN "+codingGateKindColumn()+" IN ? AND "+codingGateValidWindow+" THEN 1 ELSE 2 END", []string{gateSyncWindow, gateReleaseAll}).Limit(1)
	reserved := tx.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND status = ?", sub.Id, CodingReservationStatusReserved)
	// A consistent read after the subscription lock sees either the intent or its committed window event.
	increases := tx.Model(&CodingPlanReservation{}).Select("1")
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		increases = increases.Table(tx.NamingStrategy.TableName("CodingPlanReservation") + " INDEXED BY idx_cpr_pending_id")
	}
	increases = increases.Where("settlement_pending = ? AND user_subscription_id = ? AND settled_at = 0", true, sub.Id).
		Where("(status = ? AND settlement_delta > 0) OR (status = ? AND settlement_delta > -reserved_quota)", CodingReservationStatusReserved, CodingReservationStatusRefunded)
	tasks := tx.Model(&Task{}).Select("1").Where("billing_pending_subscription_id = ? AND billing_settle_pending = ? AND billing_pending_target > quota", sub.Id, true)
	fields := "epoch, " + clock + " AS now, COALESCE((?),0) AS pending, (?) AS reserved, (EXISTS (?) OR EXISTS (?)) AS increasing"
	args := []any{pending, reserved.Session(&gorm.Session{}).Select("COUNT(*)"), increases, tasks}
	if lease.seatLimit > 0 {
		fields += ", (?) AS seat_reserved"
		args = append(args, reserved.Where("seat_id = ?", lease.seatID).Select("COUNT(*)"))
	}
	// v4 升级前已有的已结算记录可能没有版本，不能把 rev=0 当作无历史。
	if sub.CodingWindowRev == 0 {
		_, long := sub.CodingWindowSeconds()
		fields += ", EXISTS (?) AS legacy"
		args = append(args, tx.Model(&CodingPlanReservation{}).Select("1").Where("user_subscription_id = ? AND window_generation = ? AND status = ? AND reserved_at >= ?", sub.Id, sub.CodingWindowGeneration, CodingReservationStatusSettled, common.GetTimestamp()-long-60))
	}
	err := tx.Model(&CodingPlanGateEpoch{}).Select(fields, args...).Where("id = ?", 1).Take(&state).Error
	if err != nil || state.Epoch == "" || state.Now <= 0 {
		return state, errCodingGateRebuilding
	}
	if sub.CodingWindowRev == 0 && state.Reserved > 0 {
		state.Legacy = true
	}
	if state.Increasing {
		return state, errCodingIntentPending
	}
	if state.Pending == 2 {
		return state, errCodingGateRebuilding
	}
	if state.Pending == 1 {
		return state, errCodingGateSyncPending
	}
	return state, nil
}

func codingGateAdmissionKeys(sid int) []string {
	hold := codingPlanGateHoldKey(sid)
	return append(codingPlanWindowAllKeys(sid), hold, codingPlanGateReadyKey(), hold+":generation", codingGateAppliedKey(sid))
}

func reserveCodingWindowCredit(tx *gorm.DB, sub *UserSubscription, member string, amount, at int64, existing bool, attempt string) (bool, error) {
	state, err := sub.admissionState(tx, codingPlanAdmissionLease{})
	if err != nil {
		return false, err
	}
	return state.reserveCredit(tx, sub, member, amount, at, existing, attempt)
}

func (state codingGateAdmissionState) reserveCredit(tx *gorm.DB, sub *UserSubscription, member string, amount, at int64, existing bool, attempt string) (bool, error) {
	short, long := sub.CodingWindowSeconds()
	bucket := codingWindowBucket(at)
	var expected string
	if existing {
		expected = fmt.Sprint(bucket)
	}
	keys := codingGateAdmissionKeys(sub.Id)
	args := []any{member, amount, short * 1000, long * 1000, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, codingWindowCenter(bucket), expected, state.Epoch, sub.CodingWindowGeneration, sub.CodingWindowRev, attempt, state.Legacy}
	// 每次 Lua 最多再清一批，给其他客户端留出执行机会。两窗均有积压也有硬上限。
	confirmed := false
	for range 2*codingPlanWindowCounterLimit/codingGatePruneBatch + 2 {
		result, err := codingPlanReserveWindowsScript.Run(context.Background(), common.RDB, keys, args...).Text()
		if err != nil {
			return false, errCodingGateRebuilding
		}
		if result == "PRUNE_MORE" {
			continue
		}
		if result == "CREDIT_EXPIRED" && !confirmed {
			pending, queryErr := pendingCodingWindowCredit(tx, sub.Id)
			if queryErr != nil {
				return false, errCodingGateRebuilding
			}
			if pending {
				return false, errCodingPlanWindowResidueBacklog
			}
			args = append(args, 1)
			confirmed = true
			continue
		}
		if result == "DUPLICATE_REQUEST" && attempt != "" {
			return false, errCodingGateRebuilding
		}
		return codingCreditResult(result, existing)
	}
	return false, errCodingPlanWindowResidueBacklog
}

func (state codingGateAdmissionState) acquireCodingPlanAdmission(tx *gorm.DB, sub *UserSubscription, lease codingPlanAdmissionLease, member, requestID string, amount, at int64) (bool, error) {
	sid := sub.Id
	short, long := sub.CodingWindowSeconds()
	attempt := common.GetUUID()
	keys := append(codingGateAdmissionKeys(sid), codingPlanRPMKey(sid), codingPlanLegacyRPMKey(sid), codingPlanConcurrencyKey(sid), codingPlanSeatConcurrencyKey(sid, lease.seatID))
	args := []any{member, amount, short * 1000, long * 1000, sub.CodingWindow5hQuota, sub.CodingWindowWeekQuota, codingWindowCenter(codingWindowBucket(at)), "", sub.CodingRPMLimit, sub.CodingConcurrencyLimit, codingPlanConcurrencyLeaseMillis, lease.seatLimit, state.Epoch, sub.CodingWindowGeneration, sub.CodingWindowRev, attempt, state.Reserved, state.SeatReserved, state.Legacy}
	ctx := context.Background()
	values, err := codingPlanAdmissionScript.Run(ctx, common.RDB, keys, args...).Slice()
	migrated := err == nil && len(values) == 2 && values[0] == "MIGRATE"
	if migrated {
		if err := acquireCodingPlanRPM(sid, requestID, sub.CodingRPMLimit); err != nil {
			return false, err
		}
		values, err = codingPlanAdmissionScript.Run(ctx, common.RDB, keys, args...).Slice()
	}
	if err != nil || len(values) != 2 {
		return true, errCodingGateRebuilding
	}
	result, _ := values[0].(string)
	switch result {
	case "RATE_LIMITED", "GATE_RECOVERING":
		return migrated || values[1] == int64(1), codingRPMResult(values)
	case "CONCURRENCY_EXCEEDED", "SEAT_CONCURRENCY_EXCEEDED", "REBUILDING":
		return migrated || values[1] == int64(1), codingConcurrencyResult(result)
	case "DUPLICATE_REQUEST":
		return false, errCodingGateRebuilding
	case "CREDIT_EXPIRED", "PRUNE_MORE":
		added, err := state.reserveCredit(tx, sub, member, amount, at, false, attempt)
		if err == nil && !added {
			return true, errCodingGateRebuilding
		}
		return true, err
	}
	added, err := codingCreditResult(result, false)
	if err == nil && !added {
		return true, errCodingGateRebuilding
	}
	return migrated || values[1] == int64(1) || added, err
}

func codingCreditResult(result string, existing bool) (bool, error) {
	switch result {
	case "OK_ADDED":
		return true, nil
	case "DUPLICATE_REQUEST":
		if existing {
			return false, errCodingGateRebuilding
		}
		return false, nil
	case "EXPIRED":
		return false, nil
	case "LOST_WINDOW":
		return false, errCodingGateLostWindow
	case "STALE_GATE":
		return false, fmt.Errorf("%w: %w", errCodingPlanWindowMemberMissing, errCodingPlanWindowStaleSentinel)
	case "MISSING_ACTIVE":
		return false, errCodingPlanWindowMemberMissing
	case "COUNTER_MISSING":
		return false, errCodingPlanWindowCounterMissing
	case "RESIDUE_BACKLOG":
		return false, errCodingPlanWindowResidueBacklog
	case "WINDOW_5H_EXCEEDED":
		return false, newCodingPlanGateError(codingplan.Code5hWindowExhausted, "Coding Plan 5h window quota exhausted")
	case "WINDOW_WEEK_EXCEEDED":
		return false, newCodingPlanGateError(codingplan.CodeWeekWindowExhausted, "Coding Plan weekly window quota exhausted")
	case "INVALID_AMOUNT":
		return false, newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan quota amount is invalid")
	default:
		return false, errCodingGateRebuilding
	}
}

// 清窗和发布代际必须原子完成，防止旧请求提交后的补写跨过重置边界。
var codingPlanClearWindowsScript = redis.NewScript(`
if redis.call('GET', KEYS[12]) ~= ARGV[1] then return redis.error_reply('HOLD_LOST') end
local current = tonumber(redis.call('GET', KEYS[11]) or '0')
if current > tonumber(ARGV[2]) then return 'STALE_GENERATION' end
redis.call('SET', KEYS[11], ARGV[2])
redis.call('UNLINK', unpack(KEYS, 1, 10))
redis.call('SET',KEYS[13],ARGV[3]..':0')
return 'OK'
`)

func clearCodingPlanWindows(subscriptionId int, owner string, generation int) error {
	return clearCodingPlanWindowsContext(context.Background(), subscriptionId, owner, generation)
}

func clearCodingPlanWindowsContext(ctx context.Context, subscriptionId int, owner string, generation int) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	hold := codingPlanGateHoldKey(subscriptionId)
	keys := append(codingPlanWindowAllKeys(subscriptionId), codingPlanWindowFloorKey(subscriptionId), hold+":generation", hold, codingGateAppliedKey(subscriptionId))
	var sub UserSubscription
	if err := DB.WithContext(ctx).Select("coding_window_rev").First(&sub, subscriptionId).Error; err != nil {
		return err
	}
	result, err := codingPlanClearWindowsScript.Run(ctx, common.RDB, keys, owner, generation, sub.CodingWindowRev).Text()
	if err != nil {
		return err
	}
	if result != "OK" {
		return fmt.Errorf("Coding Plan reset rejected: %s", result)
	}
	return nil
}

func releaseCodingPlanGateState(subscriptionId, seatID int, requestId string) error {
	return releaseCodingPlanGateStateContext(context.Background(), subscriptionId, seatID, requestId)
}

func releaseCodingPlanGateStateContext(ctx context.Context, subscriptionId, seatID int, requestId string) error {
	if err := codingPlanGateRedisReady(); err != nil {
		return err
	}
	keys := append(codingPlanWindowAllKeys(subscriptionId), codingPlanGateHoldKey(subscriptionId))
	keys = append(keys, codingPlanConcurrencyKeys(subscriptionId, seatID)...)
	return codingGateCompensationResult(codingPlanReleaseInflightScript.Run(ctx, common.RDB, keys, codingGateMember(requestId), codingGateMember(requestId)).Text())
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

var codingGateUnavailable, codingGateRebuilt atomic.Uint64

func TakeCodingPlanGateCounters() (unavailable, rebuilt uint64) {
	return codingGateUnavailable.Swap(0), codingGateRebuilt.Swap(0)
}

func admitCodingPlan(req CodingPlanAdmissionRequest, free bool) (out *SubscriptionPreConsumeResult, admissionErr error) {
	stuckFailClosed := false
	defer func() {
		if e, ok := admissionErr.(*CodingPlanGateError); ok && e.Code == codingplan.CodeGateUnavailable {
			if stuckFailClosed {
				codingGateIntentFailClosed.Add(1)
			} else {
				codingGateUnavailable.Add(1)
			}
		}
	}()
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

	if common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1 {
		return nil, errCodingGateRebuilding
	}

	// 补偿认领和重建都在事务外进行，重试必须重新获取行锁并复核所有条件。
	// 瞬态意图等待与窗口确认共享一个有界预算：未就绪返回 429 coding_gate_busy 而非 5xx。
	intentDeadline := time.Now().Add(codingAdmissionIntentBudget)
	var syncWindowDeadline time.Time
	var reset, rebuild bool
	staleCatchUps := 0
	intentAttempts := 0
	postBudgetRetries := 0
	syncAttempts := 0
	for {
		result, _, err := preConsumeCodingPlanSubscriptionTx(req)
		switch {
		case errors.Is(err, errCodingIntentPending):
			remaining := time.Until(intentDeadline)
			if remaining <= 0 {
				// Point-in-time single-query snapshot with its own short timeout:
				//   stuck=true  -> an over-age intent or task positive settlement is stuck: 503 fail-closed.
				//   young=true  -> only healthy young intents remain: 429 backpressure with Retry-After.
				//   both false  -> all intents drained right as the budget ended: retry admission once.
				stuck, young, checkErr := readCodingPlanIntentStateSnapshot(req.SubscriptionId)
				if checkErr != nil {
					// DB read failure is an infrastructure/database fault, not a proven stuck intent:
					// count it in codingGateUnavailable and fail closed with 503.
					common.SysLog(common.LogText("Coding Plan intent snapshot read failed for subscription %d: %s", req.SubscriptionId, checkErr.Error()))
					return nil, errCodingGateRebuilding
				}
				if !stuck && !young && postBudgetRetries < 2 {
					postBudgetRetries++
					intentDeadline = time.Now().Add(500 * time.Millisecond)
					continue
				}
				if stuck || !young {
					// stuck, or still non-converged after drain retries: fail closed.
					stuckFailClosed = stuck
					common.SysLog(common.LogText("Coding Plan positive intent confirmation timeout (stuck=%v) for subscription %d", stuck, req.SubscriptionId))
					return nil, errCodingGateRebuilding
				}
				// Only young healthy in-flight settlement intents exist right now. Admission still
				// refuses to admit before intent confirmation, but returns 429 with Retry-After.
				return nil, newCodingPlanGateBusyError("Coding Plan positive settlement is busy, retry shortly")
			}
			intentAttempts++
			time.Sleep(min(codingAdmissionRetryDelay(intentAttempts), remaining))
		case errors.Is(err, errCodingResetPending):
			if reset || common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1 {
				return nil, errCodingGateRebuilding
			}
			if _, err := FinishPendingCodingPlanReset(req.SubscriptionId); err != nil {
				return nil, errCodingGateRebuilding
			}
			reset = true
		case errors.Is(err, errCodingGateSyncPending):
			if syncWindowDeadline.IsZero() {
				syncWindowDeadline = time.Now().Add(codingAdmissionWindowBudget)
			}
			remSync := time.Until(syncWindowDeadline)
			if remSync <= 0 {
				return nil, newCodingPlanGateBusyError("Coding Plan window confirmation pending, retry shortly")
			}
			syncAttempts++
			syncErr := runCodingWindowSingleFlight(req.SubscriptionId, syncWindowDeadline)
			if syncErr != nil && !errors.Is(syncErr, errCodingWindowFlightWaitExpired) {
				common.SysLog(common.LogText("Coding Plan window sync failed for subscription %d: %s", req.SubscriptionId, syncErr.Error()))
				return nil, errCodingGateRebuilding
			}
			// Backoff poll with jitter so waiters do not hammer subscription row lock every 15ms.
			poll := min(time.Duration(syncAttempts)*10*time.Millisecond, 80*time.Millisecond) + time.Duration(randJitterMs(10))*time.Millisecond
			time.Sleep(min(poll, time.Duration(max(0, int64(time.Until(syncWindowDeadline))))))
		case codingPlanWindowRecoveryRequired(err):
			if errors.Is(err, errCodingPlanWindowStaleSentinel) {
				caughtUp, forceRebuild, catchErr := catchUpStaleCodingPlanAppliedRev(req.SubscriptionId)
				if catchErr != nil {
					var gateBusy *CodingPlanGateError
					if errors.As(catchErr, &gateBusy) && gateBusy.Code == codingplan.CodeGateBusy {
						return nil, catchErr
					}
					return nil, errCodingGateRebuilding
				}
				if caughtUp && staleCatchUps < 2 {
					staleCatchUps++
					continue
				}
				if !forceRebuild {
					if !caughtUp {
						return nil, newCodingPlanGateBusyError("Coding Plan window revision converging, retry shortly")
					}
				}
			}
			if rebuild || RebuildCodingPlanGateState(req.SubscriptionId) != nil {
				return nil, errCodingGateRebuilding
			}
			rebuild = true
		default:
			return result, err
		}
	}
}

func randJitterMs(maxMs int64) int64 {
	if maxMs <= 0 {
		return 0
	}
	return rand.Int64N(maxMs + 1)
}

var errCodingResetPending = errors.New("Coding Plan reset pending")

// 只补仍在执行的两层租约。窗口由提交时的持久事件修复，不能重放最初的请求金额。
var codingGateEnsureMemberScript = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==1 then return 'RETRY' end
if redis.call('EXISTS',KEYS[2])==0 then return 'GATE_RECOVERING' end
local clock=redis.call('TIME')
local now=tonumber(clock[1])*1000+math.floor(tonumber(clock[2])/1000)
local lease=tonumber(ARGV[2])
for i=3,#KEYS do
    redis.call('ZADD',KEYS[i],'NX',now+lease,ARGV[1])
    redis.call('PEXPIRE',KEYS[i],lease*4)
end
return 'OK'
`)

func ensureCodingPlanAdmissionMembers(req CodingPlanAdmissionRequest, lease codingPlanAdmissionLease, events codingGateEvents) {
	sid := req.SubscriptionId
	seat := lease.seatID
	if lease.seatLimit <= 0 {
		seat = 0
	}
	keys := append([]string{codingPlanGateHoldKey(sid), codingPlanGateReadyKey()}, codingPlanConcurrencyKeys(sid, seat)...)
	if events.applyCommitted(keys[2:]) || codingPlanGateRedisReady() != nil {
		return
	}
	member := codingGateMember(req.RequestId)
	// 免费请求或同步失败时一次复核两层。缺失时只在锁内确认仍 reserved 后补回。
	pipe := common.RDB.Pipeline()
	for _, key := range keys[2:] {
		pipe.ZScore(context.Background(), key, member)
	}
	_, err := pipe.Exec(context.Background())
	_ = pipe.Close()
	if !errors.Is(err, redis.Nil) {
		return
	}
	for attempt := range 20 {
		if attempt > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		retry := false
		err := DB.Transaction(func(tx *gorm.DB) error {
			var sub UserSubscription
			if err := lockForUpdate(tx).Select("id").First(&sub, sid).Error; err != nil {
				return err
			}
			var r CodingPlanReservation
			q := tx.Select("id").Where("request_id = ? AND status = ?", req.RequestId, CodingReservationStatusReserved).Limit(1).Find(&r)
			if q.Error != nil || q.RowsAffected == 0 {
				return q.Error
			}
			result, err := codingGateEnsureMemberScript.Run(context.Background(), common.RDB, keys, member, codingPlanConcurrencyLeaseMillis).Text()
			if err != nil {
				return err
			}
			switch result {
			case "OK":
				return nil
			case "RETRY":
				retry = true
				return nil
			case "GATE_RECOVERING":
				return errors.New("Coding Plan gate recovery pending")
			default:
				return errors.New("unexpected Coding Plan gate repair response: " + result)
			}
		})
		if err != nil {
			common.SysLog(common.LogText("Coding Plan gate repair failed for subscription %d: %s", sid, err.Error()))
			return
		}
		if !retry {
			return
		}
	}
	common.SysLog(common.LogText("Coding Plan gate repair timed out for subscription %d", sid))
}

type codingPlanAdmissionLease struct {
	seatID, seatLimit int
}

// 订阅已锁定。预读席位限制后仍在令牌、席位锁内核对。
func (sub *UserSubscription) codingPlanAdmissionLease(tx *gorm.DB, req CodingPlanAdmissionRequest) codingPlanAdmissionLease {
	var lease codingPlanAdmissionLease
	if sub.CodingTeamSeats <= 0 {
		return lease
	}
	var seat CodingPlanSeat
	err := tx.Table(tx.NamingStrategy.TableName("CodingPlanToken")+" AS t").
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
func codingPlanExistingPreConsumeResult(db *gorm.DB, sub *UserSubscription, record *SubscriptionPreConsumeRecord, req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, error) {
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
	usage, err := seat.checkReservationBudget(tx, req.Amount)
	if err != nil {
		return 0, nil, err
	}
	return token.SeatId, usage, nil
}

func (seat *CodingPlanSeat) checkReservationBudget(tx *gorm.DB, amount int64) (*CodingPlanSeatUsage, error) {
	if seat.BudgetMode != CodingSeatBudgetEnforced {
		return nil, nil
	}
	usage, err := lockCodingSeatUsage(tx, seat.UserSubscriptionId, seat.Id)
	if err != nil {
		return nil, err
	}
	if amount > seat.BudgetQuota-usage.SettledQuota-usage.ReservedQuota {
		return nil, newCodingPlanGateError(codingplan.CodeSeatBudgetExhausted, "Coding Plan seat budget exhausted")
	}
	return &usage, nil
}

// preConsumeCodingPlanSubscriptionTx 在数据库事务内完成月额度预扣并写入 reservation 记录。
func preConsumeCodingPlanSubscriptionTx(req CodingPlanAdmissionRequest) (*SubscriptionPreConsumeResult, bool, error) {
	result := &SubscriptionPreConsumeResult{}
	duplicate := false
	var events codingGateEvents
	var acquired, queued bool
	var lease codingPlanAdmissionLease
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
		if sub.UserId == req.UserId && sub.CodingEnabled && sub.CodingResetPending {
			return errCodingResetPending
		}
		lease = sub.codingPlanAdmissionLease(tx, req)
		var existing SubscriptionPreConsumeRecord
		query := lockForUpdate(tx).Where("request_id = ?", req.RequestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			if matched, err := codingGateEpochMatchesTx(tx); err != nil || !matched {
				return errCodingGateRebuilding
			}
			var err error
			result, err = codingPlanExistingPreConsumeResult(tx, &sub, &existing, req)
			if err == nil {
				result.CodingSeatConcurrencyLease = lease.seatID > 0 && lease.seatLimit > 0
			}
			duplicate = true
			return err
		}

		if sub.UserId != req.UserId || !sub.CodingEnabled {
			return newCodingPlanGateError(codingplan.CodeSubscriptionMissing, "Coding Plan subscription is unavailable")
		}
		state, err := sub.admissionState(tx, lease)
		if err != nil {
			return err
		}
		now := state.Now
		if sub.Status != "active" || sub.EndTime <= max(now, common.GetTimestamp()) {
			return newCodingPlanGateError(codingplan.CodeSubscriptionExpired, "Coding Plan subscription has expired")
		}
		if sub.CodingConcurrencyLimit <= 0 || sub.CodingWindow5hQuota <= 0 || sub.CodingWindowWeekQuota <= 0 {
			return newCodingPlanGateError(codingplan.CodeGateUnavailable, "Coding Plan limit configuration is invalid")
		}
		// 行锁内先判重再申请。重建获取 hold 后用同一行锁等待已通过 Lua 的事务提交。
		member := codingGateMember(req.RequestId)
		var gateErr error
		acquired, gateErr = state.acquireCodingPlanAdmission(tx, &sub, lease, member, req.RequestId, req.Amount, now)
		if errors.Is(gateErr, errCodingGateLostWindow) {
			queued = true
			return tx.Model(&sub).UpdateColumn("coding_gate_recovery", true).Error
		}
		if gateErr != nil {
			return gateErr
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
			if _, err := getSubscriptionPlanByIdTx(tx, sub.PlanId); err != nil {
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
			ExecutionState:   codingExecutionAdmitted,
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
		if err := postCodingUsageWithProjection(tx, &sub, event, usage, true); err != nil {
			return err
		}

		if req.Amount > 0 {
			if err := events.syncWindow(tx, &sub, reservation, gateSyncWindow, member); err != nil {
				return err
			}
		} else if err := events.advance(tx, &sub, reservation); err != nil {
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
	if queued {
		err = errCodingGateRebuilding
	}
	if err != nil {
		if acquired {
			releaseCodingPlanFailedAdmission(req.SubscriptionId, lease.seatID, req.RequestId)
		}
		return nil, false, err
	}
	if !duplicate {
		ensureCodingPlanAdmissionMembers(req, lease, events)
	}
	return result, duplicate, nil
}

const (
	codingExecutionAdmitted  = "admitted"
	codingExecutionStarted   = "executing"
	codingExecutionUncertain = "uncertain"
)

// BeginCodingPlanExecution must commit before the funding session can authorize upstream work.
func BeginCodingPlanExecution(requestID string) error {
	result := DB.Model(&CodingPlanReservation{}).
		Where("request_id = ? AND status = ? AND settlement_pending = ? AND execution_state = ?", requestID, CodingReservationStatusReserved, false, codingExecutionAdmitted).
		Update("execution_state", codingExecutionStarted)
	if result.Error != nil {
		common.SysError(common.LogText("Coding Plan execution marker failed for request %s: %s", requestID, result.Error.Error()))
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	// 幂等重放（同一请求已在执行）沿用原状态；只有真正不可执行的记录才拒绝。
	var current CodingPlanReservation
	if err := DB.Select("status", "settlement_pending", "execution_state").
		Where("request_id = ?", requestID).Limit(1).Find(&current).Error; err != nil {
		return err
	}
	if current.Status == CodingReservationStatusReserved && !current.SettlementPending && current.ExecutionState == codingExecutionStarted {
		return nil
	}
	return newCodingPlanGateError(codingplan.CodeInvalidQuota, "Coding Plan reservation is unavailable for execution")
}

// TouchCodingPlanReservation 刷新执行中请求的 reservation 时间。
func TouchCodingPlanReservation(requestId string) error {
	if strings.TrimSpace(requestId) == "" || DB == nil {
		return nil
	}
	return DB.Model(&CodingPlanReservation{}).
		Where("request_id = ? AND status = ?", requestId, CodingReservationStatusReserved).
		Updates(map[string]any{
			"updated_at": GetDBTimestamp(),
			// A resumed heartbeat invalidates a previously observed manual settlement.
			"execution_state": gorm.Expr("CASE WHEN execution_state = ? THEN ? ELSE execution_state END", codingExecutionUncertain, codingExecutionStarted),
		}).Error
}

// The first durable intent freezes the reservation amount until settlement commits.
func codingReservationAwaitingIntent(tx *gorm.DB, requestID string) *gorm.DB {
	return tx.Model(&CodingPlanReservation{}).
		Where("request_id = ? AND settlement_pending = ?", requestID, false).
		Where("status = ? OR (status = ? AND settled_at = 0)", CodingReservationStatusReserved, CodingReservationStatusRefunded)
}

var ErrCodingPlanSettlementIntent = errors.New("Coding Plan settlement intent was not confirmed")

// The first transaction must survive a crash before posting the charge.
func publishCodingSettlementIntent(requestId string, delta int64) (int, error) {
	var sid int
	publish := func(tx *gorm.DB) error {
		var locked UserSubscription
		ref := tx.Model(&CodingPlanReservation{}).Select("user_subscription_id").Where("request_id = ?", requestId)
		if err := lockForUpdate(tx).Select("id").Where("id = (?)", ref).Take(&locked).Error; err != nil {
			return err
		}
		sid = locked.Id
		return codingReservationAwaitingIntent(tx, requestId).Where("user_subscription_id = ?", sid).
			Updates(map[string]any{"settlement_pending": true, "settlement_delta": delta, "intent_at_ms": codingIntentClockExpr()}).Error
	}
	if err := DB.Transaction(publish); err != nil {
		if markErr := DB.Transaction(publish); markErr != nil {
			common.SysError(common.LogText("CRITICAL Coding Plan settlement intent unconfirmed request=%q delta=%d: %s", requestId, delta, markErr.Error()))
			return 0, errors.Join(ErrCodingPlanSettlementIntent, err, markErr)
		}
		return 0, err
	}
	return sid, nil
}

// SettleCodingPlanReservation commits the net charge once. A late settlement keeps the refund history.
func SettleCodingPlanReservation(requestId string, delta int64) error {
	sid, err := publishCodingSettlementIntent(requestId, delta)
	if err != nil {
		return err
	}
	var sub UserSubscription
	var events codingGateEvents
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&sub, sid).Error; err != nil {
			return err
		}
		var r CodingPlanReservation
		if err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, sub.Id).First(&r).Error; err != nil {
			return err
		}
		if r.Status == CodingReservationStatusSettled || r.SettledAt > 0 {
			if r.SettlementPending || r.SettlementDelta != 0 {
				return tx.Model(&r).Updates(map[string]any{"settlement_pending": false, "settlement_delta": 0, "intent_at_ms": 0}).Error
			}
			return nil
		}
		if !r.SettlementPending || r.SettlementDelta != delta {
			return errors.New("Coding Plan settlement intent changed")
		}
		return settleLockedCodingReservation(tx, &sub, &r, delta, &events)
	})
	if err != nil {
		return err
	}
	events.apply()
	return nil
}

func settleLockedCodingReservation(tx *gorm.DB, sub *UserSubscription, r *CodingPlanReservation, delta int64, events *codingGateEvents) error {
	requestId := r.RequestId
	r.SettlementPending, r.SettlementDelta = false, 0
	r.IntentAtMs = 0
	r.ExecutionState = ""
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
	default:
		return errors.New("invalid Coding Plan reservation status")
	}
	if err := tx.Save(r).Error; err != nil {
		return err
	}
	e := codingEvent(sub, r, kind, "")
	if kind == "settle" {
		e.ReservedDelta = -r.ReservedQuota
	}
	e.SettledDelta = r.SettledQuota
	if err := postCodingUsageWithProjection(tx, sub, e, nil, true); err != nil {
		return err
	}
	if kind == "late_settle" {
		return events.advance(tx, sub, r)
	}
	if delta != 0 {
		return events.syncWindow(tx, sub, r, gateReleaseAll, "")
	}
	return events.enqueue(tx, CodingPlanGateCompensation{EventKey: "settle_release:" + requestId, UserSubscriptionId: sub.Id, RequestId: requestId, SeatId: r.SeatId, Kind: gateReleaseConcurrency, WindowRev: sub.CodingWindowRev})
}

var lastCodingSettlementID CodingMaintenanceCursor

// RetryPendingCodingPlanSettlements rotates past failures even when timestamps tie.
func RetryPendingCodingPlanSettlements(limit int) error {
	return RetryPendingCodingPlanSettlementsContext(context.Background(), limit)
}

func RetryPendingCodingPlanSettlementsContext(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = 50
	}
	rows, err := nextCodingPage(ctx, &lastCodingSettlementID, &CodingPlanReservation{}, limit, func(q *gorm.DB, rows *[]CodingPlanReservation) error {
		return q.Select("id", "request_id", "settlement_delta").Where("settlement_pending = ?", true).Find(rows).Error
	}, func(r CodingPlanReservation) int64 { return int64(r.Id) })
	if err != nil {
		return err
	}
	var first error
	for _, r := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := SettleCodingPlanReservation(r.RequestId, r.SettlementDelta); err != nil {
			if first == nil {
				first = fmt.Errorf("request %s: %w", r.RequestId, err)
			}
			if touchErr := DB.WithContext(ctx).Model(&r).Where("settlement_pending = ?", true).Update("updated_at", common.GetTimestamp()).Error; touchErr != nil {
				common.SysError(common.LogText("Coding Plan settlement retry timestamp failed for request %s: %s", r.RequestId, touchErr.Error()))
			}
		}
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
	if prev.Status != CodingReservationStatusReserved || prev.SettlementPending || prev.ExecutionState == codingExecutionUncertain {
		return errors.New("Coding Plan reservation is closed")
	}
	if delta > 0 && (codingPlanGateRedisReady() != nil || common.RDB.Exists(context.Background(), codingPlanGateReadyKey()).Val() != 1) {
		return errCodingGateRebuilding
	}
	rebuild := false
	for attempt := 0; ; attempt++ {
		err := adjustCodingPlanReservation(&prev, delta)
		switch {
		case errors.Is(err, errCodingIntentPending), errors.Is(err, errCodingGateSyncPending):
			if attempt >= 10 {
				return errCodingGateRebuilding
			}
			time.Sleep(time.Millisecond << min(attempt, 4))
			if errors.Is(err, errCodingGateSyncPending) && syncPendingCodingWindows(prev.UserSubscriptionId) != nil {
				return errCodingGateRebuilding
			}
		case codingPlanWindowRecoveryRequired(err):
			if rebuild || RebuildCodingPlanGateState(prev.UserSubscriptionId) != nil {
				return errCodingGateRebuilding
			}
			rebuild = true
		default:
			return err
		}
	}
}

func adjustCodingPlanReservation(prev *CodingPlanReservation, delta int64) error {
	requestId := prev.RequestId
	var enteredAt int64
	if delta > 0 && prev.ReservedQuota == 0 {
		enteredAt = GetDBTimestamp()
	}
	var events codingGateEvents
	var credit, attempt string
	var queued bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked UserSubscription
		if err := lockForUpdate(tx).First(&locked, prev.UserSubscriptionId).Error; err != nil {
			return err
		}
		var record SubscriptionPreConsumeRecord
		if err := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestId, locked.Id).First(&record).Error; err != nil {
			return err
		}
		var r CodingPlanReservation
		if err := lockForUpdate(tx).First(&r, prev.Id).Error; err != nil {
			return err
		}
		if r.Status != CodingReservationStatusReserved || r.SettlementPending || r.ExecutionState == codingExecutionUncertain || r.Revision != prev.Revision || record.Status == "refunded" || delta < -r.ReservedQuota {
			return errors.New("Coding Plan reservation changed")
		}
		if delta > 0 && (locked.CodingGateRecovery || locked.CodingResetPending) {
			return errCodingGateRebuilding
		}
		var state codingGateAdmissionState
		if delta > 0 {
			var err error
			state, err = locked.admissionState(tx, codingPlanAdmissionLease{})
			if err != nil {
				return err
			}
		}
		var usage *CodingPlanSeatUsage
		if delta > 0 && r.SeatId > 0 {
			seat, err := lockCodingSeat(tx, locked.Id, r.SeatId)
			if errors.Is(err, errInvalidCodingSeat) {
				return newCodingPlanGateError(codingplan.CodeSeatDisabled, "Coding Plan seat is unavailable")
			}
			if err != nil {
				return err
			}
			// Admission fixed the seat. Even an archived seat retains its budget for this request.
			usage, err = seat.checkReservationBudget(tx, delta)
			if err != nil {
				return err
			}
		}
		if delta > 0 && r.WindowGeneration == locked.CodingWindowGeneration {
			if enteredAt > 0 {
				r.ReservedAt = enteredAt
			}
			// 同一请求可多次补差，每次使用不同信用，防止迟到的释放吞掉下一次预占。
			attempt = common.GetUUID()
			member := codingGateMember(attempt)
			added, err := state.reserveCredit(tx, &locked, member, delta, r.ReservedAt, r.ReservedQuota > 0, attempt)
			if added || errors.Is(err, errCodingGateRebuilding) {
				// An I/O error can follow a successful Lua write. Rollback checks ownership.
				credit = member
			}
			if errors.Is(err, errCodingGateLostWindow) {
				queued = true
				return tx.Model(&locked).UpdateColumn("coding_gate_recovery", true).Error
			}
			if err != nil {
				return err
			}
		}
		if delta > 0 && ((locked.AmountTotal > 0 && delta > locked.AmountTotal-locked.AmountUsed) || delta > math.MaxInt64-r.ReservedQuota) {
			return newCodingPlanGateError(codingplan.CodeMonthlyQuotaExhausted, "Coding Plan monthly quota exhausted")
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
		if err := postCodingUsageWithProjection(tx, &locked, e, usage, true); err != nil {
			return err
		}
		return events.syncWindow(tx, &locked, &r, gateSyncWindow, credit)
	})
	if queued {
		return errCodingGateRebuilding
	}
	if err == nil {
		events.apply()
	} else if credit != "" {
		// COMMIT 回执丢失时仍由提交的事件接管信用。
		var committed CodingPlanGateCompensation
		q := DB.Select("event_key").Where("user_subscription_id = ? AND request_id = ? AND credit_member = ? AND kind = ?", prev.UserSubscriptionId, requestId, credit, gateSyncWindow).Limit(1).Find(&committed)
		if q.Error != nil {
			return errors.Join(err, q.Error)
		}
		if q.RowsAffected > 0 {
			if retryErr := ApplyCodingPlanGateCompensations([]string{committed.EventKey}); retryErr != nil {
				return errors.Join(err, retryErr)
			}
			return err
		}
		rollback := CodingPlanGateCompensation{EventKey: "rollback:" + credit + ":" + strconv.FormatInt(delta, 10) + ":" + attempt, Kind: gateReleaseCredit, UserSubscriptionId: prev.UserSubscriptionId, RequestId: requestId, CreditMember: credit}
		if cleanupErr := rollback.apply(); cleanupErr != nil {
			if enqueueErr := EnqueueCodingPlanGateCompensation(DB, &rollback); enqueueErr != nil {
				common.SysLog(common.LogText("Coding Plan window rollback enqueue failed for request %s: %s", requestId, enqueueErr.Error()))
			}
		}
	}
	return err
}

// RefundCodingPlanSubscription only cleans up an uncommitted request. Committed tasks use Task.RefundFunding.
func RefundCodingPlanSubscription(requestId string) error {
	_, err := refundCodingPlanSubscription(requestId, 0)
	return err
}

// A nonzero cutoff additionally requires proof that execution never started.
func refundCodingPlanSubscription(requestId string, cutoff int64) (bool, error) {
	if strings.TrimSpace(requestId) == "" || DB == nil {
		return false, nil
	}
	var ref CodingPlanReservation
	q := DB.Where("request_id = ?", requestId).Limit(1).Find(&ref)
	if q.Error != nil {
		return false, q.Error
	}
	if q.RowsAffected == 0 {
		return false, nil
	}
	changed := false
	var retry []string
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
		var r CodingPlanReservation
		if err := lockForUpdate(tx).First(&r, ref.Id).Error; err != nil {
			return err
		}
		if r.SettlementPending || r.SettledAt != 0 || r.ExecutionState == codingExecutionUncertain {
			return nil
		}
		if cutoff != 0 && (r.ExecutionState != codingExecutionAdmitted || r.UpdatedAt <= 0 || r.UpdatedAt > cutoff) {
			return nil
		}
		if r.Status == CodingReservationStatusRefunded {
			return tx.Model(&CodingPlanGateCompensation{}).Where("request_id = ? AND kind = ? AND resolved_at = 0", requestId, gateReleaseAll).Pluck("event_key", &retry).Error
		}
		if r.Status != CodingReservationStatusReserved {
			return nil
		}
		r.Revision++
		e := codingEvent(&sub, &r, "refund", "")
		e.ReservedDelta = -r.ReservedQuota
		if record.Id != 0 {
			if err := tx.Model(&record).Update("status", "refunded").Error; err != nil {
				return err
			}
		}
		r.Status = CodingReservationStatusRefunded
		r.ExecutionState = ""
		if err := tx.Save(&r).Error; err != nil {
			return err
		}
		changed = true
		if err := postCodingUsageWithProjection(tx, &sub, e, nil, true); err != nil {
			return err
		}
		return events.syncWindow(tx, &sub, &r, gateReleaseAll, "")
	})
	if err != nil {
		return false, err
	}
	events.apply()
	if err := ApplyCodingPlanGateCompensations(retry); err != nil {
		common.SysLog(common.LogText("Coding Plan gate compensation pending: %s", err.Error()))
	}
	return changed, nil
}

const (
	codingPlanReservationStaleSeconds int64 = 2 * 60 * 60
	codingPlanReservationSweepLimit         = 200
)

// SweepStaleCodingPlanReservations 保留从队首扫描、只返回成功退款数的单批接口。
func SweepStaleCodingPlanReservations(olderThanSeconds int64, limit int) (int, error) {
	var cursor CodingPlanSweepCursor
	stats, err := cursor.Sweep(context.Background(), olderThanSeconds, limit, 1)
	return stats.Refunded, err
}

// 每个维护任期独占游标。冻结本圈截止时间，持续新增的陈旧行不会无限推迟回绕。
type CodingPlanSweepCursor struct {
	Cutoff, UpdatedAt int64
	ID                int
}

type CodingPlanSweepStats struct {
	Scanned, Refunded, Uncertain, Failed, Skipped int
	OldestAge                                     int64
}

func (cursor *CodingPlanSweepCursor) Sweep(ctx context.Context, olderThanSeconds int64, limit, batches int) (CodingPlanSweepStats, error) {
	var stats CodingPlanSweepStats
	if DB == nil {
		return stats, nil
	}
	if olderThanSeconds <= 0 {
		olderThanSeconds = codingPlanReservationStaleSeconds
	}
	if limit <= 0 {
		limit = codingPlanReservationSweepLimit
	}
	now := GetDBTimestamp()
	if cursor.Cutoff == 0 {
		cursor.Cutoff = now - olderThanSeconds
	}
	stale := DB.WithContext(ctx).Model(&CodingPlanReservation{}).
		Where("status = ? AND settlement_pending = ? AND updated_at > 0 AND updated_at <= ?", CodingReservationStatusReserved, false, cursor.Cutoff).
		Where("execution_state <> ?", codingExecutionUncertain).Session(&gorm.Session{})
	for range batches {
		var rows []CodingPlanReservation
		page := stale.Where("updated_at > ? OR (updated_at = ? AND id > ?)", cursor.UpdatedAt, cursor.UpdatedAt, cursor.ID)
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// SQLite 无统计信息时会选 settlement_pending=false，遍历几乎所有历史记录。
			page = page.Table(DB.NamingStrategy.TableName("CodingPlanReservation") + " INDEXED BY idx_cpr_status_sub")
		}
		if err := page.Select("id", "updated_at", "request_id", "execution_state", "user_subscription_id", "reserved_quota").
			Order("updated_at, id").Limit(limit + 1).Find(&rows).Error; err != nil {
			return stats, err
		}
		for _, r := range rows[:min(limit, len(rows))] {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			stats.Scanned++
			stats.OldestAge = max(stats.OldestAge, now-r.UpdatedAt)
			cursor.UpdatedAt, cursor.ID = r.UpdatedAt, r.Id
			if r.ExecutionState != codingExecutionAdmitted {
				result := stale.Where("id = ? AND execution_state = ?", r.Id, r.ExecutionState).Updates(map[string]any{"execution_state": codingExecutionUncertain, "revision": gorm.Expr("revision + 1")})
				if result.Error != nil {
					stats.Failed++
					common.SysError(common.LogText("CRITICAL Coding Plan uncertain settlement marker failed request=%q: %s", r.RequestId, result.Error.Error()))
				} else if result.RowsAffected > 0 {
					stats.Uncertain++
					common.SysError(common.LogText("CRITICAL Coding Plan settlement uncertain request=%q subscription=%d reserved=%d; verify actual charge before settlement", r.RequestId, r.UserSubscriptionId, r.ReservedQuota))
				} else {
					stats.Skipped++
				}
				continue
			}
			changed, err := refundCodingPlanSubscription(r.RequestId, cursor.Cutoff)
			switch {
			case err != nil:
				stats.Failed++
				if stats.Failed <= 3 {
					common.SysLog(common.LogText("Coding Plan stale reservation sweep failed for request %s: %s", r.RequestId, err.Error()))
				}
			case changed:
				stats.Refunded++
			default:
				stats.Skipped++
			}
		}
		if len(rows) <= limit {
			*cursor = CodingPlanSweepCursor{}
			break
		}
	}
	return stats, nil
}
