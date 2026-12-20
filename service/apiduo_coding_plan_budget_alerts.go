package service

import (
	"errors"
	"html"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

const (
	notifyTypeCodingPlanSeatBudget = "coding_plan_seat_budget"
	codingBudgetDue                = "status = 'pending' AND next_retry_at <= ? AND (claim_until = 0 OR claim_until <= ?)"
)

var (
	codingPlanSeatBudgetAlertBatch       = 50
	codingPlanSeatBudgetNotifyFn         = NotifyUser
	codingPlanSeatBudgetAlertMaxAttempts = 5
)

func FlushCodingPlanSeatBudgetAlerts(limit int) error {
	if limit <= 0 {
		limit = codingPlanSeatBudgetAlertBatch
	}
	now := common.GetTimestamp()
	var due []model.CodingPlanSeatBudgetAlert
	if err := model.DB.Where(codingBudgetDue, now, now).Order("id").Limit(limit).Find(&due).Error; err != nil {
		return err
	}
	type cycle struct {
		subID, seatID int
		start         int64
	}
	var order []cycle
	groups := make(map[cycle][]model.CodingPlanSeatBudgetAlert)
	for _, a := range due {
		key := cycle{a.UserSubscriptionId, a.SeatId, a.CycleStart}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], a)
	}
	var first error
	for _, key := range order {
		if err := deliverCodingSeatBudgetAlerts(groups[key]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func deliverCodingSeatBudgetAlerts(rows []model.CodingPlanSeatBudgetAlert) error {
	now := common.GetTimestamp()
	until := now + 60
	var claimed []model.CodingPlanSeatBudgetAlert
	// Claim in id order in one short transaction so two workers cannot split the same batch.
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		for _, a := range rows {
			result := tx.Model(&a).Where(codingBudgetDue, now, now).Where("attempts = ?", a.Attempts).
				Updates(map[string]any{"claim_until": until, "attempts": gorm.Expr("attempts + 1"), "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				a.Attempts++
				claimed = append(claimed, a)
			}
		}
		return nil
	})
	if err != nil || len(claimed) == 0 {
		return err
	}

	group := claimed[0]
	var sub model.UserSubscription
	if err := model.DB.Select("id", "user_id", "start_time").Where("id = ? AND coding_enabled = ? AND status = ? AND end_time > ?", group.UserSubscriptionId, true, "active", now).Limit(1).Find(&sub).Error; err != nil {
		return err
	}
	var budget model.CodingPlanSeatBudget
	if sub.Id != 0 && sub.StartTime == group.CycleStart {
		budget, err = model.ReadCodingPlanSeatBudget(nil, sub.Id, group.SeatId)
		if err != nil {
			return err
		}
	}
	var stale, ids []int
	threshold := 0
	for _, a := range claimed {
		if budget.BudgetQuota <= 0 || budget.Percent < a.Threshold {
			stale = append(stale, a.Id)
			continue
		}
		ids = append(ids, a.Id)
		threshold = max(threshold, a.Threshold)
	}
	if len(stale) > 0 {
		if err := model.DB.Where("status = ? AND claim_until = ? AND id IN ?", "pending", until, stale).Delete(&model.CodingPlanSeatBudgetAlert{}).Error; err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var owner model.User
	if err := model.DB.Select("id", "email", "setting", "status").Where("id = ?", sub.UserId).Limit(1).Find(&owner).Error; err != nil {
		return err
	}
	setting := owner.GetSetting()
	current := model.DB.Model(&model.CodingPlanSeatBudgetAlert{}).Where("status = ? AND claim_until = ? AND id IN ?", "pending", until, ids)
	if !common.QuotaRemindEnabled || owner.Id == 0 || owner.Status != common.UserStatusEnabled || (setting.QuotaWarningEnabled != nil && !*setting.QuotaWarningEnabled) {
		return current.Updates(map[string]any{"status": "skipped", "updated_at": common.GetTimestamp(), "claim_until": 0}).Error
	}
	// Refunds can retract a pending row while the group is being prepared.
	var owned int64
	if err := current.Session(&gorm.Session{}).Count(&owned).Error; err != nil {
		return err
	}
	if owned != int64(len(ids)) || common.GetTimestamp() >= until {
		return current.Update("claim_until", 0).Error
	}
	params := map[string]any{
		"Seat":           strings.NewReplacer("\r", " ", "\n", " ").Replace(budget.Name),
		"SubscriptionId": sub.Id, "Percent": budget.Percent, "Threshold": threshold,
	}
	subject := i18n.Translate(setting.Language, i18n.MsgCodingSeatBudgetSubject, params)
	if setting.NotifyType == "" || setting.NotifyType == dto.NotifyTypeEmail {
		params["Seat"] = html.EscapeString(budget.Name)
	}
	content := i18n.Translate(setting.Language, i18n.MsgCodingSeatBudgetContent, params)
	sendErr := codingPlanSeatBudgetNotifyFn(owner.Id, owner.Email, setting, dto.NewNotify(notifyTypeCodingPlanSeatBudget, subject, content, nil))
	now = common.GetTimestamp()
	if sendErr == nil {
		return current.Updates(map[string]any{"status": "sent", "sent_at": now, "last_error": "", "claim_until": 0, "next_retry_at": 0, "updated_at": now}).Error
	}
	message := []rune(common.MaskSensitiveInfo(sendErr.Error()))
	for _, a := range claimed {
		if a.Threshold > budget.Percent {
			continue
		}
		status, retry := "failed", now
		if a.Attempts < codingPlanSeatBudgetAlertMaxAttempts {
			status = "pending"
			retry += min(3600, int64(60)<<min(a.Attempts-1, 6))
		}
		if err := model.DB.Model(&a).Where("status = ? AND attempts = ? AND claim_until = ?", "pending", a.Attempts, until).
			Updates(map[string]any{"status": status, "last_error": string(message[:min(len(message), 255)]), "next_retry_at": retry, "claim_until": 0, "updated_at": now}).Error; err != nil {
			return errors.Join(sendErr, err)
		}
	}
	return sendErr
}
