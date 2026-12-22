package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errMidjourneyPending = errors.New("Midjourney charge has not settled")

// 非空意图表示应收，不能按已扣款退款。任务轮询可以用同一身份和日志时间续办。
func (task *Midjourney) FreezeSubmissionLog(c *gin.Context, params RecordConsumeLogParams) error {
	options := taskLogOptionsSnapshot()
	at := common.GetTimestamp()
	entry := Log{Type: LogTypeConsume, CreatedAt: at, UserId: task.UserId, ChannelId: task.GetBillingChannelId(), TokenId: task.TokenId, Quota: task.Quota, ModelName: params.ModelName, Group: params.Group}
	if c != nil {
		entry.RequestId = c.GetString(common.RequestIdKey)
	}
	if c != nil && options.consume {
		params.Quota, params.ChannelId, params.TokenId = entry.Quota, entry.ChannelId, entry.TokenId
		entry = *buildConsumeLog(c, task.UserId, params, at)
	}
	ensureLogRequestId(&entry)
	payload, err := common.Marshal(taskBillingPayload{MJAttempt: common.GetUUID(), Delta: entry, InitialRequestID: entry.RequestId, ConsumeDisabled: !options.consume, NodeName: common.NodeName, Export: options.export})
	if err == nil {
		task.BillingIntent = LongText(payload)
	}
	return err
}

// 待扣期间也参与账期检查。仅结算事务可将该占位替换成可投递的消费事件。
func (task *Midjourney) insertWithBillingIntent() error {
	var payload taskBillingPayload
	if err := common.UnmarshalJsonStr(string(task.BillingIntent), &payload); err != nil {
		return err
	}
	p := registerLogProducer(payload.Delta, false, false)
	defer p.finish()
	if p.expired.Load() {
		return ErrTaskBillingClosed
	}
	for attempt := range 2 {
		prepared := false
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(task).Error; err != nil {
				return err
			}
			hold := TaskBillingLogOutbox{TaskId: -int64(task.Id), EventKey: fmt.Sprintf("mj_pending:%d", task.Id), Payload: task.BillingIntent, CreatedAt: payload.Delta.CreatedAt, NextRetryAt: math.MaxInt64}
			if err := tx.Create(&hold).Error; err != nil {
				return err
			}
			prepared = true
			return nil
		})
		if err == nil {
			return nil
		}
		if !prepared {
			// GORM 在占位写入前就已回填主键，事务回滚不会重置它。
			task.Id = 0
			return &mjInsertError{err}
		}
		committed, probeErr := task.verifyInsertion(payload)
		if probeErr != nil {
			return &mjInsertError{errors.Join(ErrQuotaCommitUnknown, err, probeErr)}
		}
		if committed {
			return nil
		}
		task.Id = 0
		if attempt == 1 {
			return &mjInsertError{err}
		}
	}
	return errMidjourneyPending
}

type mjInsertError struct{ cause error }

func (e *mjInsertError) Error() string { return e.cause.Error() }
func (e *mjInsertError) Unwrap() error { return e.cause }

// 主键冲突等待原事务结束。占位可能已由轮询替换为正式事件，两者都须属于同一次请求。
func (task *Midjourney) verifyInsertion(payload taskBillingPayload) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx := DB.WithContext(ctx).Begin()
	if tx.Error != nil {
		return false, tx.Error
	}
	defer tx.Rollback()
	probe := Midjourney{Id: task.Id, MjId: "probe-" + common.GetUUID()}
	if err := tx.Select("id", "mj_id").Clauses(clause.OnConflict{DoNothing: true}).Create(&probe).Error; err != nil {
		return false, err
	}
	var row Midjourney
	if err := lockForUpdate(tx).Take(&row, task.Id).Error; err != nil {
		return false, err
	}
	if row.MjId == probe.MjId {
		return false, nil
	}
	if row.MjId != task.MjId || row.UserId != task.UserId || row.TokenId != task.TokenId || row.BillingTokenRef != task.BillingTokenRef || row.GetBillingChannelId() != task.GetBillingChannelId() || row.Action != task.Action {
		return false, ErrTaskReceiptConflict
	}
	key := fmt.Sprintf("mj_submit:%d", task.Id)
	if row.BillingIntent != "" {
		if row.BillingIntent != task.BillingIntent || row.Quota != task.Quota {
			return false, ErrTaskReceiptConflict
		}
		key = fmt.Sprintf("mj_pending:%d", task.Id)
	}
	if err := task.verifyBillingEvent(tx, key, payload); err != nil {
		return false, err
	}
	return true, nil
}

func (task *Midjourney) verifyBillingEvent(tx *gorm.DB, key string, payload taskBillingPayload) error {
	var outbox TaskBillingLogOutbox
	if err := lockForUpdate(tx).Where("task_id=? AND event_key=?", -int64(task.Id), key).Take(&outbox).Error; err != nil {
		return err
	}
	var actual taskBillingPayload
	if common.UnmarshalJsonStr(string(outbox.Payload), &actual) != nil || actual.MJAttempt == "" || actual.MJAttempt != payload.MJAttempt ||
		actual.InitialRequestID != payload.InitialRequestID || actual.Delta.CreatedAt != payload.Delta.CreatedAt ||
		actual.Delta.Quota != task.Quota || actual.Delta.UserId != task.UserId || actual.Delta.TokenId != task.TokenId ||
		actual.Delta.ChannelId != task.GetBillingChannelId() || actual.Delta.RequestId != payload.InitialRequestID || actual.Delta.Type != LogTypeConsume {
		return ErrTaskReceiptConflict
	}
	return nil
}

type midjourneyChargeFailure struct {
	cause                        error
	fundingAttempt, tokenAttempt int
}

func (e *midjourneyChargeFailure) Error() string { return e.cause.Error() }
func (e *midjourneyChargeFailure) Unwrap() error { return e.cause }

func (task *Midjourney) RecordChargeGap(err error) {
	var payload taskBillingPayload
	_ = common.UnmarshalJsonStr(string(task.BillingIntent), &payload)
	var failure *midjourneyChargeFailure
	if !errors.As(err, &failure) {
		failure = &midjourneyChargeFailure{}
	}
	phase := "midjourney_submission"
	var insert *mjInsertError
	if errors.As(err, &insert) {
		phase = "midjourney_insert"
	}
	state := "rolled_back"
	if outcome := TaskTransactionOutcome(err); outcome == TaskCommitPending || outcome == TaskCommitConflict || errors.Is(err, ErrQuotaCommitUnknown) {
		state = "unknown"
	}
	funding, token := "not_attempted", "not_attempted"
	if failure.fundingAttempt != 0 {
		funding = state
	}
	if failure.tokenAttempt != 0 {
		token = state
	}
	at := payload.Delta.CreatedAt
	if at == 0 {
		at = common.GetTimestamp()
	}
	recordLogGap(&Log{Type: LogTypeConsume, UserId: task.UserId, CreatedAt: at, RequestId: task.MjId, Quota: task.Quota}, fmt.Sprintf("phase=%s task_pk=%d attempt=%q request=%q channel=%d token_id=%d token_ref=%q expected=%d source=wallet funding=%s token=%s funding_attempt=%d token_attempt=%d transaction=%s log=pending", phase, task.Id, payload.MJAttempt, payload.InitialRequestID, task.GetBillingChannelId(), task.TokenId, task.BillingTokenRef, task.Quota, funding, token, failure.fundingAttempt, failure.tokenAttempt, state))
}

func (task *Midjourney) ChargeWithLog(ctx context.Context) (bool, error) {
	if task.BillingIntent == "" {
		return false, nil
	}
	var payload taskBillingPayload
	if err := common.UnmarshalJsonStr(string(task.BillingIntent), &payload); err != nil {
		return false, err
	}
	entry := payload.Delta
	// 旧版同步上传记录可凭主键、凭据摘要及原占位安全收敛。
	legacyUpload := task.Action == constant.MjActionUpload && task.Progress == "100%" && task.Status == "SUCCESS"
	if task.Id <= 0 || task.MjId == "" && !legacyUpload || task.UserId <= 0 || task.Quota < 0 || entry.Type != LogTypeConsume || entry.CreatedAt <= 0 || entry.RequestId == "" || entry.RequestId != payload.InitialRequestID || entry.UserId != task.UserId || entry.ChannelId != task.GetBillingChannelId() || entry.TokenId != task.TokenId || entry.Quota != task.Quota {
		return false, errors.New("invalid Midjourney billing intent")
	}
	key := fmt.Sprintf("mj_submit:%d", task.Id)
	producer := registerLogProducer(entry, false, true)
	defer producer.finish()
	if producer.expired.Load() {
		return false, ErrTaskBillingClosed
	}
	charged, err := task.chargeLocked(ctx, key, producer, payload)
	if err != nil {
		return false, err
	}
	task.BillingIntent = ""
	delivery, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := flushTaskBillingLogs(delivery, DB.Where("event_key = ?", key), 1); err != nil {
		common.SysError(common.LogText("Midjourney submission outbox pending for task %d: %s", task.Id, err.Error()))
	}
	return charged, nil
}

func (task *Midjourney) chargeLocked(ctx context.Context, key string, p *logProducer, payload taskBillingPayload) (bool, error) {
	if task.TokenId > 0 {
		guard := tokenStateLock(task.TokenId)
		if err := guard.lockContext(ctx); err != nil {
			return false, err
		}
		defer guard.Unlock()
		if err := reconcileTokenLockedContext(ctx, task.TokenId); err != nil {
			return false, err
		}
	}
	wallet := walletLock(task.UserId)
	wallet.Lock()
	defer wallet.Unlock()
	if _, ok := walletCommitUnknown.Load(task.UserId); ok {
		return false, ErrQuotaCommitUnknown
	}
	charged := false
	amount := task.Quota
	var token Token
	var failure midjourneyChargeFailure
	err := taskBillingTransaction(DB.WithContext(ctx), payload.Delta.CreatedAt, func(tx *gorm.DB) error {
		var stored Midjourney
		if err := lockForUpdate(tx).Where("id=? AND mj_id=? AND user_id=?", task.Id, task.MjId, task.UserId).Take(&stored).Error; err != nil {
			return err
		}
		if stored.Action != task.Action || stored.TokenId != task.TokenId || stored.BillingTokenRef != task.BillingTokenRef || stored.GetBillingChannelId() != task.GetBillingChannelId() {
			return errors.New("Midjourney billing identity changed")
		}
		if stored.BillingIntent == "" {
			// 轮询可能已扣费或退款。沿用原事件核验，不能再执行资金和缓存增量。
			if err := task.verifyBillingEvent(tx, key, payload); err != nil {
				return err
			}
			task.Quota = stored.Quota
			return nil
		}
		if stored.BillingIntent != task.BillingIntent || stored.Quota != amount {
			return ErrTaskReceiptConflict
		}
		if err := p.startAdjustment(amount); err != nil {
			return err
		}
		var user User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "quota", "username").Take(&user, task.UserId).Error; err != nil {
			return err
		}
		if payload.Delta.Username == "" {
			payload.Delta.Username = user.Username
		}
		if task.TokenId > 0 {
			if err := lockForUpdate(tx.Unscoped()).Select("id", "user_id", "key", "name", "remain_quota", "used_quota").Take(&token, task.TokenId).Error; err != nil {
				return err
			}
			if !(tokenOwner{task.UserId, task.BillingTokenRef}).matches(token) {
				return errors.New("Midjourney credential changed")
			}
			if payload.Delta.TokenName == "" {
				payload.Delta.TokenName = token.Name
			}
			if _, err := (tokenBalance{token.RemainQuota, token.UsedQuota}).adjusted(-amount); err != nil {
				return err
			}
		}
		if _, err := (tokenBalance{Remaining: user.Quota}).adjusted(-amount); err != nil {
			return err
		}
		failure.fundingAttempt = amount
		result := tx.Unscoped().Model(&User{}).Where("id=?", user.Id).Updates(map[string]any{"quota": gorm.Expr("quota - ?", amount), "used_quota": gorm.Expr("used_quota + ?", amount), "request_count": gorm.Expr("request_count + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if token.Id > 0 && amount > 0 {
			failure.tokenAttempt = amount
			result = tx.Unscoped().Model(&Token{}).Where("id=? AND user_id=?", token.Id, user.Id).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", amount), "used_quota": gorm.Expr("used_quota + ?", amount), "accessed_time": common.GetTimestamp()})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		if amount > 0 {
			result = tx.Model(&Channel{}).Where("id=?", stored.GetBillingChannelId()).Update("used_quota", gorm.Expr("used_quota + ?", amount))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		result = tx.Model(&stored).Where("billing_intent <> ?", "").Update("billing_intent", "")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errMidjourneyPending
		}
		result = tx.Where("event_key=? AND task_id=? AND delivered_at=0", fmt.Sprintf("mj_pending:%d", task.Id), -int64(task.Id)).Delete(&TaskBillingLogOutbox{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errMidjourneyPending
		}
		charged = true
		return saveTaskLogIntent(tx, -int64(stored.Id), key, payload)
	})
	if charged && amount > 0 {
		if common.RedisEnabled {
			refreshWalletLocked(task.UserId)
		}
		if token.Id > 0 {
			if err == nil {
				syncTokenQuotaLocked(token.Id, token.Key, -amount)
			} else {
				distrustTokenQuota(token.Id)
			}
		}
	}
	if err != nil {
		failure.cause = err
		return false, &failure
	}
	return charged, nil
}
