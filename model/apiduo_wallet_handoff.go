package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 钱包预扣、退款交接和批量刷盘使用同一分片。不得在持有钱包分片时等待 Token 分片。
var walletGuards [256]sync.Mutex

// 仅 Redis 不可用且没有批次在途时允许继续使用主库条件预扣。
type walletRecovery uint8

const (
	walletDBOnly walletRecovery = iota
	walletNeedsVerification
)

var walletRebuild sync.Map // user ID -> walletRecovery
var walletCommitUnknown sync.Map

// 旧批次在新请求写入前失败。只用批次自身的标识和有符号增量留证。
type priorQuotaBatch struct {
	account   string
	id, delta int
	once      sync.Once
}

func (b *priorQuotaBatch) Error() string {
	return fmt.Sprintf("previous %s batch requires reconciliation", b.account)
}
func (b *priorQuotaBatch) Unwrap() error { return ErrQuotaCommitUnknown }

func IsPriorQuotaGap(err error) bool {
	var batch *priorQuotaBatch
	return errors.As(err, &batch)
}

func RecordPriorQuotaGap(err error, userID int, requestID string) bool {
	var b *priorQuotaBatch
	if !errors.As(err, &b) {
		return false
	}
	b.once.Do(func() {
		kind, amount := LogTypeRefund, b.delta
		if amount < 0 {
			kind, amount = LogTypeConsume, -amount
		}
		recordLogGap(&Log{UserId: userID, Type: kind, Quota: amount, CreatedAt: common.GetTimestamp(), RequestId: "batch-" + common.GetUUID()}, fmt.Sprintf("phase=prior_batch account=%s account_id=%d batch_delta=%d transaction=unknown blocked_request=%q reservation=not_attempted attempted=0", b.account, b.id, b.delta, requestID))
	})
	return true
}

func priorTokenBatchError(id int, err error) error {
	if errors.Is(err, ErrQuotaCommitUnknown) {
		if raw, ok := uncertainTokenBatches.Load(id); ok {
			last := raw.(tokenBatchAttempt)
			if last.prior != nil {
				return errors.Join(last.prior, err)
			}
			return errors.Join(&priorQuotaBatch{account: "token", id: id, delta: last.delta}, err)
		}
	}
	return err
}

func walletLock(id int) *sync.Mutex { return &walletGuards[uint(id)%uint(len(walletGuards))] }

func walletDelta(id int) int {
	batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
	defer batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()
	return batchUpdateStores[BatchUpdateTypeUserQuota][id]
}

func walletReadyLocked(id int) error {
	if raw, unknown := walletCommitUnknown.Load(id); unknown {
		return raw.(*priorQuotaBatch)
	}
	if _, dirty := walletRebuild.Load(id); dirty && common.RedisEnabled {
		return rebuildWalletLocked(id)
	}
	return nil
}

// 分片外提交的授信和任务重试一律从主库及未落库批次恢复，不重放增量。
// RearmWalletQuotaReminderIfRecovered 在钱包/订阅正向余额变动（退款、回滚）后恢复
// 低余额提醒标记。调用方不得持有钱包分片锁：内部读取余额会再次取得该锁。
func RearmWalletQuotaReminderIfRecovered(userId int) {
	rearmWalletQuotaReminderIfRecovered(userId)
}

func refreshWallet(id int) {
	if !common.RedisEnabled || id <= 0 {
		return
	}
	g := walletLock(id)
	g.Lock()
	defer g.Unlock()
	refreshWalletLocked(id)
}

func refreshWalletLocked(id int) {
	walletRebuild.Store(id, walletNeedsVerification)
	if err := rebuildWalletLocked(id); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.SysError(common.LogText("Wallet cache reconciliation pending for user %d: %s", id, err.Error()))
	}
}

func rebuildWalletLocked(id int) error {
	if raw, unknown := walletCommitUnknown.Load(id); unknown {
		return raw.(*priorQuotaBatch)
	}
	if err := invalidateUserCache(id); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var user User
	if err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&User{}).Where("id = ?", id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		return lockForUpdate(tx).Omit("password", "access_token").Take(&user, id).Error
	}); err != nil {
		// 撤销已完成且主库没有可鉴权的账户，无需再为该 ID 重建缓存。
		if errors.Is(err, gorm.ErrRecordNotFound) {
			walletRebuild.Delete(id)
		}
		return err
	}
	balance, err := (tokenBalance{Remaining: user.Quota}).adjusted(walletDelta(id))
	if err != nil {
		return err
	}
	user.Quota = balance.Remaining
	if _, err := publishWalletSnapshot(user); err != nil {
		return err
	}
	walletRebuild.Delete(id)
	return nil
}

// 保持钱包批次在提交前可见。提交回执不确定时拒绝盲目重放，交接文件保留供人工复核。
func flushWalletBatch(ctx context.Context, id, used, requests int) error {
	guard := walletLock(id)
	guard.Lock()
	defer guard.Unlock()
	return flushWalletLocked(ctx, id, used, requests)
}

func flushWalletLocked(ctx context.Context, id, used, requests int) error {
	if raw, unknown := walletCommitUnknown.Load(id); unknown {
		return raw.(*priorQuotaBatch)
	}
	delta := walletDelta(id)
	if delta == 0 && used == 0 && requests == 0 {
		batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
		delete(batchUpdateStores[BatchUpdateTypeUserQuota], id)
		batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()
		return nil
	}
	wrote := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Unscoped().Model(&User{}).Where("id = ?", id).Updates(map[string]any{
			"quota": gorm.Expr("quota + ?", delta), "used_quota": gorm.Expr("used_quota + ?", used), "request_count": gorm.Expr("request_count + ?", requests),
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		wrote = true
		return nil
	})
	if err != nil {
		if wrote && delta != 0 {
			batch := &priorQuotaBatch{account: "wallet", id: id, delta: delta}
			walletCommitUnknown.Store(id, batch)
			_ = invalidateUserCache(id)
			return errors.Join(batch, err)
		}
		return err
	}
	batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
	delete(batchUpdateStores[BatchUpdateTypeUserQuota], id)
	batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()
	return nil
}

func FlushSubmissionWallet(userID int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := flushWalletBatch(ctx, userID, 0, 0); err != nil {
		return fmt.Errorf("wallet handoff: %w", err)
	}
	return nil
}

func FlushSubmissionToken(tokenID int) error {
	if tokenID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g := tokenStateLock(tokenID)
	if err := g.lockContext(ctx); err != nil {
		// 即使驱动刚刚返回且在途标记已撤销，未取得锁也不能证明该批尚未提交。
		if writing, ok := tokenBatchWriting.Load(tokenID); ok {
			return errors.Join(ErrQuotaCommitUnknown, fmt.Errorf("token batch in flight (delta=%d): %w", writing, err))
		}
		return errors.Join(ErrQuotaCommitUnknown, err)
	}
	defer g.Unlock()
	return flushTokenQuotaLocked(ctx, tokenID)
}

// UPDATE 命中行不能证明曾发送 COMMIT。跟随 GORM 的默认写事务，分别记录提交尝试和明确回滚。
type quotaWriteReceipt struct {
	gorm.ConnPool
	commitSent bool
	rolledBack bool
}

type quotaWriteTx struct {
	gorm.ConnPool
	gorm.TxCommitter
	receipt *quotaWriteReceipt
}

func (r *quotaWriteReceipt) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	var tx gorm.ConnPool
	var err error
	switch pool := r.ConnPool.(type) {
	case gorm.TxBeginner:
		tx, err = pool.BeginTx(ctx, opts)
	case gorm.ConnPoolBeginner:
		tx, err = pool.BeginTx(ctx, opts)
	default:
		return nil, gorm.ErrInvalidTransaction
	}
	if err != nil {
		return nil, err
	}
	committer, ok := tx.(gorm.TxCommitter)
	if !ok {
		return nil, gorm.ErrInvalidTransaction
	}
	return &quotaWriteTx{ConnPool: tx, TxCommitter: committer, receipt: r}, nil
}

func (tx *quotaWriteTx) Commit() error {
	tx.receipt.commitSent = true
	return tx.TxCommitter.Commit()
}

func (tx *quotaWriteTx) Rollback() error {
	err := tx.TxCommitter.Rollback()
	if err == nil {
		tx.receipt.rolledBack = true
	}
	return err
}

var ErrQuotaCommitUnknown = errors.New("quota write outcome is unknown")

func trackedQuotaWrite() (*gorm.DB, *quotaWriteReceipt) {
	db := DB.Session(&gorm.Session{Context: DB.Statement.Context, NewDB: true})
	r := &quotaWriteReceipt{ConnPool: db.Statement.ConnPool}
	db.Statement.ConnPool = r
	return db, r
}

func (r *quotaWriteReceipt) outcome(result *gorm.DB) error {
	if result.Error != nil && !r.rolledBack && (result.SkipDefaultTransaction || r.commitSent && result.RowsAffected > 0) {
		return errors.Join(ErrQuotaCommitUnknown, result.Error)
	}
	return result.Error
}

// 钱包分片锁覆盖发布及复核。元数据写入不等待该锁，取消折扣等同版本变更也必须重新读取。
func publishWalletSnapshot(user User) (*UserBase, error) {
	if err := populateUserCache(user); err != nil {
		// EVAL 执行后可能丢回执，无论能否删除都隔离该代哈希。
		_ = invalidateUserCache(user.Id)
		if errors.Is(err, ErrUserAuthCachePending) {
			walletRebuild.Store(user.Id, walletNeedsVerification)
			return nil, err
		}
		if _, dirty := walletRebuild.Load(user.Id); !dirty {
			walletRebuild.Store(user.Id, walletDBOnly)
		}
		return nil, err
	}
	snapshot := user.ToBaseUser()
	for range 3 {
		current, err := GetUserById(user.Id, false)
		if err != nil {
			return nil, errors.Join(ErrUserAuthCachePending, err)
		}
		next := current.ToBaseUser()
		next.Quota = user.Quota
		if *snapshot == *next {
			return next, nil
		}
		if err := updateUserCache(*current); err != nil {
			return nil, errors.Join(ErrUserAuthCachePending, err)
		}
		snapshot = next
	}
	return nil, errors.Join(ErrUserAuthCachePending, errors.New("wallet metadata changed repeatedly during publication"))
}

func walletDBOnlyAllowed(id int) bool {
	mode, _ := walletRebuild.Load(id)
	_, unknown := walletCommitUnknown.Load(id)
	return mode == walletDBOnly && !unknown && walletDelta(id) == 0
}

// 仅处理已接受请求的余额，软删除保留原账户主键。新请求的预扣仍受默认查询范围限制。
func SettleWalletDelta(id, delta int) error {
	if delta == 0 {
		return nil
	}
	if id <= 0 {
		return gorm.ErrRecordNotFound
	}
	guard := walletLock(id)
	guard.Lock()
	defer guard.Unlock()
	if common.BatchUpdateEnabled {
		var user User
		if err := DB.Unscoped().Select("id").Take(&user, id).Error; err != nil {
			return err
		}
		addNewRecord(BatchUpdateTypeUserQuota, id, delta)
	} else if err := writeWalletDelta(id, delta, true); err != nil {
		if common.RedisEnabled {
			walletRebuild.Store(id, walletNeedsVerification)
		}
		return err
	}
	syncWalletDeltaLocked(id, int64(delta))
	return nil
}

func writeWalletDelta(id, delta int, accepted bool) error {
	if delta == 0 {
		return nil
	}
	db, receipt := trackedQuotaWrite()
	if accepted {
		db = db.Unscoped()
	}
	query := db.Model(&User{}).Where("id = ?", id)
	if delta > 0 {
		if err := common.ValidateWalletQuota(delta); err != nil {
			return err
		}
		query = query.Where("quota <= ?", common.MaxWalletQuota-delta)
	}
	result := query.Update("quota", gorm.Expr("quota + ?", delta))
	if result.Error != nil {
		return receipt.outcome(result)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	if delta > 0 {
		var count int64
		lookup := DB
		if accepted {
			lookup = lookup.Unscoped()
		}
		if err := lookup.Model(&User{}).Where("id = ?", id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrWalletQuotaLimitExceeded
		}
	}
	return gorm.ErrRecordNotFound
}

// 只从当前主库快照鉴权，即使丢回执的发布实际成功，也不能返回发布前的旧设置。
func walletDatabaseSnapshot(id int, cause error) (*UserBase, error) {
	if !walletDBOnlyAllowed(id) || errors.Is(cause, ErrUserAuthCachePending) {
		return nil, cause
	}
	current, err := GetUserById(id, false)
	if err != nil {
		return nil, err
	}
	if floor, e := getUserAuthVersionFloor(id); e == nil && floor > current.AuthVersion {
		return nil, ErrUserAuthCachePending
	}
	return current.ToBaseUser(), nil
}
