package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 统一顺序为 Token 分片锁、主库行锁、Redis。批删按分片编号升序加锁。
type tokenStateGuard struct {
	sync.Mutex
	changed atomic.Uint64
	epoch   atomic.Uint64
}

var tokenStateLocks [256]tokenStateGuard
var tokenMutationSequence atomic.Uint64

func tokenStateLock(id int) *tokenStateGuard {
	return &tokenStateLocks[uint(id)%uint(len(tokenStateLocks))]
}

func (g *tokenStateGuard) Unlock() {
	g.changed.Store(tokenMutationSequence.Add(1))
	g.Mutex.Unlock()
}

func (g *tokenStateGuard) lockContext(ctx context.Context) error {
	if g.TryLock() {
		return nil
	}
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if g.TryLock() {
				return nil
			}
		}
	}
}

func lockTokenMutations(ids []int) func() {
	var needed [len(tokenStateLocks)]bool
	for _, id := range ids {
		needed[uint(id)%uint(len(needed))] = true
	}
	for i, yes := range needed {
		if yes {
			tokenStateLocks[i].Lock()
		}
	}
	return func() {
		for i, yes := range needed {
			if yes {
				tokenStateLocks[i].Unlock()
			}
		}
	}
}

func pendingTokenQuota(id int) int {
	batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
	defer batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	return batchUpdateStores[BatchUpdateTypeTokenQuota][id]
}

// 同一 Token 的写操作由分片锁串行化。驱动重发同一个 EVAL 时复用序号，迟到的旧命令不能重复改余额。
var tokenOperationSequence atomic.Uint64

func tokenQuotaOperation() string {
	return fmt.Sprintf("%020d", tokenOperationSequence.Add(1))
}

const tokenQuotaEpochGuard = `
if redis.call('HGET',KEYS[1],'QuotaEpoch') ~= ARGV[4] then return -1 end
local previous = redis.call('HGET',KEYS[1],'QuotaOperation')
if previous then
  if previous == ARGV[5] then
    local outcome = tonumber(redis.call('HGET',KEYS[1],'QuotaOutcome'))
    if outcome == nil then return redis.error_reply('token operation outcome uncertain') end
    return outcome
  end
  if previous > ARGV[5] then return -1 end
end
redis.call('HSET',KEYS[1],'QuotaOperation',ARGV[5],'QuotaOutcome','pending')
local function applyQuota()
`

const tokenQuotaRemember = `
end
local result = applyQuota()
redis.call('HSET',KEYS[1],'QuotaOutcome',result)
return result`

var tokenQuotaBoot = common.GetUUID()

func quotaEpoch(id int) string {
	return tokenQuotaBoot + ":" + strconv.FormatUint(tokenStateLock(id).epoch.Load(), 10)
}

func distrustTokenQuota(id int) {
	tokenStateLock(id).epoch.Add(1)
}

type tokenBalance struct{ Remaining, Used int }

func (b tokenBalance) adjusted(delta int) (tokenBalance, error) {
	next := tokenBalance{b.Remaining + delta, b.Used - delta}
	if delta > 0 && (next.Remaining < b.Remaining || next.Used > b.Used) || delta < 0 && (next.Remaining > b.Remaining || next.Used < b.Used) {
		return tokenBalance{}, errors.New("token quota overflow")
	}
	return next, nil
}

type tokenBatchAttempt struct {
	// APIDUO:billing-recovery:BEGIN
	prior *priorQuotaBatch
	// APIDUO:billing-recovery:END
	before, after tokenBalance
	delta         int
	unknown       bool
	deferred      []int
}

var uncertainTokenBatches sync.Map // token id -> tokenBatchAttempt，仅在 COMMIT 未决及其后续结算排队时保留
var tokenBatchesClosing atomic.Bool
var tokenBatchWriting sync.Map // token id -> 当前持锁写入的增量，覆盖驱动等待 COMMIT 回执的窗口

func flushTokenQuota(id int) error {
	guard := tokenStateLock(id)
	guard.Lock()
	defer guard.Unlock()
	return flushTokenQuotaLocked(context.Background(), id)
}

// 单实例内所有额度变更先经过同一分片。COMMIT 断连后先重新锁行，无法证明结果则停止该 Token 的写入。
func flushTokenQuotaLocked(ctx context.Context, id int) error {
	for {
		delta := pendingTokenQuota(id)
		raw, ok := uncertainTokenBatches.Load(id)
		last, _ := raw.(tokenBatchAttempt)
		if ok && last.delta != delta {
			return errors.Join(ErrQuotaCommitUnknown, fmt.Errorf("token %d frozen batch changed", id))
		}
		if err := writeTokenBatch(ctx, id, delta, last); err != nil {
			return err
		}
		// 只有旧批次确认后才能提升下一笔；不能把后来的结算合入旧批次的核对口径。
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		if len(last.deferred) == 0 {
			delete(batchUpdateStores[BatchUpdateTypeTokenQuota], id)
			uncertainTokenBatches.Delete(id)
			batchTokenOwners.Delete(id)
			batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
			if ok && common.RedisEnabled && !tokenBatchesClosing.Load() {
				// 未决队列期间不增量修改 Redis；末笔确认后按主库重建，失败仍由代次守卫拒绝旧值。
				refresh, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				var token Token
				if err := DB.WithContext(refresh).Select("id", "key").Take(&token, id).Error; err == nil {
					_, _, _ = loadTokenLocked(refresh, id, token.Key, nil)
				}
			}
			return nil
		}
		next := tokenBatchAttempt{delta: last.deferred[0], deferred: last.deferred[1:]}
		batchUpdateStores[BatchUpdateTypeTokenQuota][id] = next.delta
		uncertainTokenBatches.Store(id, next)
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	}
}

func writeTokenBatch(ctx context.Context, id, delta int, last tokenBatchAttempt) error {
	if delta != 0 {
		tokenBatchWriting.Store(id, delta)
		defer tokenBatchWriting.Delete(id)
		var attempt tokenBatchAttempt
		wrote := false
		unverified := last.unknown
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var stored Token
			if err := lockForUpdate(tx.Unscoped()).Select("id", "user_id", "key", "remain_quota", "used_quota").Take(&stored, id).Error; err != nil {
				return err
			}
			if saved, ok := batchTokenOwners.Load(id); ok && !saved.(tokenOwner).matches(stored) {
				return errors.New("token batch identity mismatch")
			}
			before := tokenBalance{stored.RemainQuota, stored.UsedQuota}
			if last.unknown {
				switch before {
				case last.after:
					return nil
				case last.before:
					unverified = false
				default:
					return fmt.Errorf("token %d batch balance requires reconciliation", id)
				}
			}
			after, err := before.adjusted(delta)
			if err != nil {
				return err
			}
			attempt = tokenBatchAttempt{before: before, after: after, delta: delta, unknown: true, deferred: last.deferred}
			fields := map[string]any{"remain_quota": after.Remaining, "used_quota": after.Used, "accessed_time": common.GetTimestamp()}
			if delta > 0 && after.Remaining > 0 {
				fields["status"] = gorm.Expr("CASE WHEN status = ? AND unlimited_quota = ? THEN ? ELSE status END", common.TokenStatusExhausted, false, common.TokenStatusEnabled)
			}
			update := tx.Unscoped().Model(&Token{}).Where("id = ? AND remain_quota = ? AND used_quota = ?", id, before.Remaining, before.Used).
				Updates(fields)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return errors.New("token balance changed during batch flush")
			}
			wrote = true
			return nil
		})
		if err != nil {
			if wrote {
				attempt.prior = &priorQuotaBatch{account: "token", id: id, delta: delta}
				uncertainTokenBatches.Store(id, attempt)
				distrustTokenQuota(id)
				return errors.Join(ErrQuotaCommitUnknown, fmt.Errorf("token %d batch commit uncertain (delta=%d): %w", id, delta, err))
			}
			if unverified {
				return errors.Join(ErrQuotaCommitUnknown, err)
			}
			return err
		}
	}
	return nil
}

func reconcileTokenLocked(id int) error {
	return reconcileTokenLockedContext(context.Background(), id)
}

func reconcileTokenLockedContext(ctx context.Context, id int) error {
	if _, unknown := uncertainTokenBatches.Load(id); !unknown {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return flushTokenQuotaLocked(ctx, id)
}

// 关停先切换为直写，再逐片等待在途入队者，最后冲刷。失败时保留增量并报告具体编号。
func ShutdownTokenQuotaBatches(ctx context.Context) error {
	tokenBatchesClosing.Store(true)
	for i := range tokenStateLocks {
		if err := tokenStateLocks[i].lockContext(ctx); err != nil {
			return err
		}
		tokenStateLocks[i].Unlock()
	}
	batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
	ids := make([]int, 0, len(batchUpdateStores[BatchUpdateTypeTokenQuota]))
	for id := range batchUpdateStores[BatchUpdateTypeTokenQuota] {
		ids = append(ids, id)
	}
	batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	var failures error
	for _, id := range ids {
		guard := tokenStateLock(id)
		if err := guard.lockContext(ctx); err != nil {
			return errors.Join(failures, err)
		}
		err := flushTokenQuotaLocked(ctx, id)
		if err != nil && ctx.Err() == nil {
			// 最终再核对一次提交结果，明确回滚的批次仍可重试。
			err = flushTokenQuotaLocked(ctx, id)
		}
		guard.Unlock()
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("token %d: %w", id, err))
		}
	}
	return failures
}

func syncTokenQuotaLocked(id int, key string, delta int) {
	if !common.RedisEnabled {
		distrustTokenQuota(id)
		return
	}
	if _, err := cacheApplyTokenQuotaDelta(id, key, int64(delta)); err != nil {
		distrustTokenQuota(id)
		common.SysError(common.LogText("token quota cache adjustment uncertain for token %d", id))
	}
}

// 资金已结算的调用以成功入队为接受点；尚未服务的预扣必须先完成旧账核对。
type tokenOwner struct {
	userID      int
	fingerprint string
}

func (o tokenOwner) matches(t Token) bool {
	return (o.userID == 0 || o.userID == t.UserId) && o.fingerprint != "" && o.fingerprint == AccessTokenFingerprint(t.Key)
}

var batchTokenOwners sync.Map // 只保存已接受批次的归属摘要，随最后一笔冲刷清除。

// 仅供已接受请求结算或补偿。鉴权及新请求预扣仍只读取有效行。
func SettleTokenDelta(userID, id int, key string, delta int) error {
	if delta == 0 || id == 0 {
		return nil
	}
	if id < 0 || userID <= 0 || key == "" {
		return gorm.ErrRecordNotFound
	}
	g := tokenStateLock(id)
	g.Lock()
	defer g.Unlock()
	owner := tokenOwner{userID, AccessTokenFingerprint(key)}
	if saved, ok := batchTokenOwners.Load(id); ok && pendingTokenQuota(id) != 0 {
		prev := saved.(tokenOwner)
		if prev.fingerprint != owner.fingerprint || prev.userID != 0 && prev.userID != userID {
			return gorm.ErrRecordNotFound
		}
	}
	if _, pending := uncertainTokenBatches.Load(id); pending {
		batchTokenOwners.Store(id, owner)
		return queueDeferredTokenLocked(id, delta)
	}
	if common.BatchUpdateEnabled && !tokenBatchesClosing.Load() {
		var t Token
		if err := DB.Unscoped().Select("id", "user_id", "key").Take(&t, id).Error; err != nil {
			return err
		}
		if !owner.matches(t) {
			return gorm.ErrRecordNotFound
		}
		batchTokenOwners.Store(id, owner)
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
	} else {
		db, receipt := trackedQuotaWrite()
		// 不在 SQL 错误日志中展开原始凭据。
		q := db.Session(&gorm.Session{Logger: logger.Discard}).Unscoped().Model(&Token{}).Where("id = ? AND user_id = ?", id, userID)
		if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			q = q.Where("BINARY "+commonKeyCol+" = ?", key)
		} else {
			q = q.Where(map[string]any{"key": key})
		}
		fields := map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", delta), "used_quota": gorm.Expr("used_quota - ?", delta), "accessed_time": common.GetTimestamp()}
		if delta > 0 {
			fields["status"] = exhaustedRecoveryStatusExpr(delta)
		}
		result := q.Updates(fields)
		if err := receipt.outcome(result); err != nil {
			distrustTokenQuota(id)
			return err
		}
		if result.RowsAffected != 1 {
			distrustTokenQuota(id)
			return gorm.ErrRecordNotFound
		}
	}
	syncTokenQuotaLocked(id, key, delta)
	if delta > 0 {
		clearStaleExhaustedTokenCacheLocked(id, key)
	}
	return nil
}

// clearStaleExhaustedTokenCacheLocked busts cached Exhausted metadata via epoch mismatch (never edits MAC-signed hash).
func clearStaleExhaustedTokenCacheLocked(id int, key string) {
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	val, err := common.RDB.HGet(ctx, getTokenCacheKey(key), "Status").Result()
	if err == nil && val == strconv.Itoa(common.TokenStatusExhausted) {
		distrustTokenQuota(id)
	}
}

// 临时保证金/并发预扣可把有限额令牌余额短暂扣到 0，触发鉴权在无 Redis 模式下把状态落库为 Exhausted。
// 当结算找零或退款（delta>0）把余额加回正数时，在同一条 UPDATE 中原子恢复 Enabled：
// 只恢复 status=Exhausted 的行，绝不触碰管理员手动禁用（Disabled）或过期（Expired）的令牌，也不增加 SQL 条数。
func exhaustedRecoveryStatusExpr(delta int) any {
	// 注意 GORM 按 key 字典序生成 SET 子句：remain_quota 排在 status 之前。
	// MySQL 单表 UPDATE 从左到右逐列赋值，执行到 status 时 remain_quota 已是新值；
	// PostgreSQL / SQLite 对同行列引用求的是语句开始前的旧值（含正在更新的列的旧快照），因此需加 delta。
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return gorm.Expr("CASE WHEN status = ? AND unlimited_quota = ? AND remain_quota > 0 THEN ? ELSE status END",
			common.TokenStatusExhausted, false, common.TokenStatusEnabled)
	}
	return gorm.Expr("CASE WHEN status = ? AND unlimited_quota = ? AND (remain_quota + ?) > 0 THEN ? ELSE status END",
		common.TokenStatusExhausted, false, delta, common.TokenStatusEnabled)
}

func applyTokenQuotaDelta(id int, key string, delta int) error {
	// APIDUO:zero-quota:BEGIN
	if delta == 0 {
		return nil
	}
	// APIDUO:zero-quota:END
	guard := tokenStateLock(id)
	guard.Lock()
	defer guard.Unlock()
	if _, ok := uncertainTokenBatches.Load(id); ok {
		return queueDeferredTokenLocked(id, delta)
	}
	return applyTokenQuotaLocked(id, key, delta)
}

func queueDeferredTokenLocked(id, delta int) error {
	raw, _ := uncertainTokenBatches.Load(id)
	last := raw.(tokenBatchAttempt)
	last.deferred = append(last.deferred, delta)
	uncertainTokenBatches.Store(id, last)
	distrustTokenQuota(id)
	if err := reconcileTokenLocked(id); err != nil {
		common.SysError(common.LogText("Token %d settled adjustment queued behind unresolved batch: %s", id, err.Error()))
	}
	return nil
}

func applyTokenQuotaLocked(id int, key string, delta int) error {
	if common.BatchUpdateEnabled && !tokenBatchesClosing.Load() {
		rememberTokenBatchLocked(id, key)
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
	} else {
		if err := persistTokenQuotaDelta(id, delta); err != nil {
			distrustTokenQuota(id)
			return err
		}
	}
	syncTokenQuotaLocked(id, key, delta)
	return nil
}

func tokenPublishKey(key string) string { return "token:publish:{" + getTokenCacheKey(key) + "}" }

// 一次性票据先于主库锁行，发布晚于只读事务确认提交。缓存不可用时只返回锁内校准过的余额。
func loadTokenLocked(ctx context.Context, id int, key string, snapshot *Token) (*Token, int, error) {
	if err := reconcileTokenLockedContext(ctx, id); err != nil {
		return nil, 0, err
	}
	var ticket string
	if common.RedisEnabled {
		ticket = common.GetUUID()
		if err := common.RDB.Set(ctx, tokenPublishKey(key), ticket, 30*time.Second).Err(); err != nil {
			ticket = ""
		}
	}
	var current Token
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return lockForUpdate(tx).Where("id = ?", id).Take(&current).Error
	})
	if err != nil {
		return nil, 0, err
	}
	if current.Key != key {
		return nil, 0, gorm.ErrRecordNotFound
	}
	if snapshot != nil && current.EditVersion() != snapshot.EditVersion() {
		return nil, 0, nil
	}
	live, err := (tokenBalance{current.RemainQuota, current.UsedQuota}).adjusted(pendingTokenQuota(id))
	if err != nil {
		return nil, 0, err
	}
	current.RemainQuota, current.UsedQuota = live.Remaining, live.Used
	if ticket == "" {
		return &current, 0, nil
	}
	code, err := publishTokenCache(current, ticket)
	if err != nil {
		distrustTokenQuota(id)
		common.SysError(common.LogText("token cache publication uncertain for token %d", id))
	}
	return &current, code, err
}

func hydrateTokenLocked(id int, key string, snapshot *Token) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, code, err := loadTokenLocked(ctx, id, key, snapshot)
	if errors.Is(err, gorm.ErrRecordNotFound) && snapshot != nil {
		return 0, nil
	}
	return code, err
}

func readLiveToken(key string, fromDB bool) (*Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before := tokenMutationSequence.Load()
	// APIDUO:token-neg-cache:BEGIN
	negCacheOn := !fromDB && tokenNegativeCacheEnabled()
	if negCacheOn {
		registerTokenNegativeCacheHooks(DB)
	}
	if negCacheOn && negCacheGet(ctx, key) {
		return nil, errTokenNegativeCached
	}
	// APIDUO:token-neg-cache:END
	var candidate *Token
	if !fromDB && common.RedisEnabled {
		candidate, _ = cacheGetTokenByKey(key)
	}
	cached := candidate != nil
	if !cached {
		candidate = &Token{}
		q := DB.WithContext(ctx)
		if common.RedisEnabled {
			q = q.Select("id")
		}
		if err := q.Where(commonKeyCol+" = ?", key).Take(candidate).Error; err != nil {
			// APIDUO:token-neg-cache:BEGIN
			if negCacheOn && isRecordNotFoundErr(err) {
				negCacheAdd(key)
			}
			// APIDUO:token-neg-cache:END
			return nil, err
		}
		// APIDUO:token-neg-cache:BEGIN
		if negCacheOn {
			negCacheClearKey(key)
		}
		// APIDUO:token-neg-cache:END
	}
	id := candidate.Id
	guard := tokenStateLock(id)
	if err := guard.lockContext(ctx); err != nil {
		return nil, err
	}
	// 首次读取前记录序号，锁内确认本分片没有完成过写入，才能复用已读快照。
	if guard.changed.Load() <= before {
		if cached && candidate.QuotaEpoch == quotaEpoch(id) {
			guard.Mutex.Unlock()
			return candidate, nil
		}
		if !common.RedisEnabled {
			if _, uncertain := uncertainTokenBatches.Load(id); !uncertain {
				live, err := (tokenBalance{candidate.RemainQuota, candidate.UsedQuota}).adjusted(pendingTokenQuota(id))
				guard.Mutex.Unlock()
				if err != nil {
					return nil, err
				}
				candidate.RemainQuota, candidate.UsedQuota = live.Remaining, live.Used
				return candidate, nil
			}
		}
	}
	defer guard.Unlock()
	if !fromDB && common.RedisEnabled && guard.changed.Load() > before {
		if hit, err := cacheGetTokenByKey(key); err == nil && hit.Id == id {
			return hit, nil
		}
	}
	current, _, err := loadTokenLocked(ctx, id, key, nil)
	if current == nil {
		return nil, err
	}
	if !fromDB && common.RedisEnabled && err == nil {
		if live, e := cacheGetTokenByKey(key); e == nil && live.Id == id {
			return live, nil
		}
	}
	return current, nil
}

// 事务外只读定位 Token，持有分片锁后再锁任务行并复查归属。
func lockTaskToken(ctx context.Context, taskID int64) (int, func(), error) {
	var row Task
	if taskID <= 0 {
		return 0, nil, errors.New("invalid task id")
	}
	if err := DB.WithContext(ctx).Select("id", "private_data").Take(&row, taskID).Error; err != nil {
		return 0, nil, err
	}
	id := row.PrivateData.TokenId
	if id <= 0 {
		return id, func() {}, nil
	}
	guard := tokenStateLock(id)
	if err := guard.lockContext(ctx); err != nil {
		return 0, nil, err
	}
	if err := reconcileTokenLockedContext(ctx, id); err != nil {
		guard.Unlock()
		return 0, nil, err
	}
	return id, guard.Unlock, nil
}

// 元数据失效只撤销鉴权签名，Redis 预扣继续使用原计数；显式调额必须先与主库对齐。
func prepareTokenCacheChange(current Token, reset bool) error {
	if _, unknown := uncertainTokenBatches.Load(current.Id); unknown || reset && pendingTokenQuota(current.Id) != 0 {
		return common.NewMessage("Conflict")
	}
	if !common.RedisEnabled {
		return nil
	}
	const script = `
if ARGV[1]=='reset' and redis.call('EXISTS',KEYS[1])==1 then
  if redis.call('HGET',KEYS[1],'RemainQuota')~=ARGV[2] or redis.call('HGET',KEYS[1],'UsedQuota')~=ARGV[3] then return 0 end
end
redis.call('DEL',KEYS[2])
if ARGV[1]=='reset' then redis.call('DEL',KEYS[1])
else redis.call('HDEL',KEYS[1],'CacheMAC') end
return 1`
	mode := "metadata"
	if reset {
		mode = "reset"
	}
	ok, err := common.RDB.Eval(context.Background(), script, []string{getTokenCacheKey(current.Key), tokenPublishKey(current.Key)}, mode, current.RemainQuota, current.UsedQuota).Int()
	if err != nil {
		return common.NewMessage("Operation failed")
	}
	if ok != 1 {
		return common.NewMessage("Conflict")
	}
	return nil
}

func (token *Token) updateMetadata(statusOnly bool) error {
	defer lockTokenMutations([]int{token.Id})()
	return DB.Transaction(func(tx *gorm.DB) error {
		var current Token
		if err := lockForUpdate(tx).First(&current, token.Id).Error; err != nil {
			return err
		}
		if err := prepareTokenCacheChange(current, !statusOnly && token.RemainQuota != current.RemainQuota); err != nil {
			return err
		}
		if statusOnly {
			// Guard stale auth write-back: only transition to Exhausted/Expired from current Enabled
			// and only when balance/expiry still satisfies it under the row lock (never overwrite Disabled).
			if token.Status == common.TokenStatusExhausted {
				if current.Status != common.TokenStatusEnabled || current.UnlimitedQuota || current.RemainQuota+pendingTokenQuota(current.Id) > 0 {
					return nil
				}
			} else if token.Status == common.TokenStatusExpired {
				if current.Status != common.TokenStatusEnabled || current.ExpiredTime == -1 || current.ExpiredTime > common.GetTimestamp() {
					return nil
				}
			}
			return tx.Model(token).Select("accessed_time", "status").Updates(token).Error
		}
		return token.updateInDB(tx)
	})
}

func rememberTokenBatchLocked(id int, key string) {
	if pendingTokenQuota(id) == 0 {
		batchTokenOwners.Store(id, tokenOwner{fingerprint: AccessTokenFingerprint(key)})
	}
}

// 旧任务只保存用户和 Token 的主键，凭据仅在模型层用于带归属条件的结算。
func RefundLegacyTaskToken(userID, tokenID, quota int) error {
	if tokenID <= 0 || quota == 0 {
		return nil
	}
	if quota < 0 {
		return errors.New("negative task token refund")
	}
	var token Token
	if err := DB.Unscoped().Select("id", "key").Where("id=? AND user_id=?", tokenID, userID).Take(&token).Error; err != nil {
		return err
	}
	return SettleTokenDelta(userID, tokenID, token.Key, quota)
}
