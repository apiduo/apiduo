package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const notifyTypeCodingPlanLedgerAlert = "coding_plan_ledger_alert"

var (
	codingPlanLedgerCursor        atomic.Int64
	codingPlanLedgerAlertMu       sync.Mutex
	codingPlanLedgerAlerts        = make(map[int]int64)
	codingPlanLedgerAlertInterval = 6 * time.Hour
	codingPlanLedgerNotifyFn      = NotifyUser
)

func ReconcileCodingPlanLedgerBatch(limit int) (checked int, mismatched int, err error) {
	return reconcileCodingPlanLedgerBatch(context.Background(), limit)
}

func reconcileCodingPlanLedgerBatch(ctx context.Context, limit int) (checked int, mismatched int, err error) {
	if limit <= 0 {
		limit = codingPlanLedgerReconcileBatch
	}
	start := int(codingPlanLedgerCursor.Load())
	ids, err := model.ListCodingPlanLedgerAuditIDs(start, limit)
	if err == nil && start != 0 && len(ids) == 0 {
		ids, err = model.ListCodingPlanLedgerAuditIDs(0, limit)
	}
	if err != nil {
		return 0, 0, err
	}
	if len(ids) == limit && len(ids) > 0 {
		codingPlanLedgerCursor.Store(int64(ids[len(ids)-1]))
	} else {
		codingPlanLedgerCursor.Store(0)
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return checked, mismatched, ctx.Err()
		}
		report, err := model.BuildCodingPlanLedgerReport(id)
		if err != nil {
			common.SysLog(common.LogText("Coding Plan ledger check failed for subscription %d: %s", id, err.Error()))
			continue
		}
		checked++
		if report.Ok {
			codingPlanLedgerAlertMu.Lock()
			delete(codingPlanLedgerAlerts, id)
			codingPlanLedgerAlertMu.Unlock()
			continue
		}
		mismatched++
		common.SysError(common.LogText("Coding Plan ledger mismatch for subscription %d: %s", id, strings.Join(report.Issues, "; ")))
		notifyCodingPlanLedgerMismatch(id, report.Issues)
	}
	return checked, mismatched, nil
}

func notifyCodingPlanLedgerMismatch(subID int, issues []string) {
	now := common.GetTimestamp()
	codingPlanLedgerAlertMu.Lock()
	if last, ok := codingPlanLedgerAlerts[subID]; ok && now-last < int64(codingPlanLedgerAlertInterval/time.Second) {
		codingPlanLedgerAlertMu.Unlock()
		return
	}
	codingPlanLedgerAlerts[subID] = now
	codingPlanLedgerAlertMu.Unlock()

	var roots []model.User
	if err := model.DB.Select("id", "email", "setting").Where("role = ? AND status = ?", common.RoleRootUser, common.UserStatusEnabled).Find(&roots).Error; err != nil {
		codingPlanLedgerAlertMu.Lock()
		delete(codingPlanLedgerAlerts, subID)
		codingPlanLedgerAlertMu.Unlock()
		common.SysLog(common.LogText("Coding Plan ledger alert recipient query failed: %s", err.Error()))
		return
	}
	params := map[string]any{"SubscriptionId": subID, "Issues": strings.Join(issues, "; ")}
	for _, root := range roots {
		setting := root.GetSetting()
		subject := i18n.Translate(setting.Language, i18n.MsgCodingLedgerMismatchSubject, params)
		content := i18n.Translate(setting.Language, i18n.MsgCodingLedgerMismatchContent, params)
		if err := codingPlanLedgerNotifyFn(root.Id, root.Email, setting, dto.NewNotify(notifyTypeCodingPlanLedgerAlert, subject, content, nil)); err != nil {
			common.SysLog(common.LogText("Coding Plan ledger alert failed for user %d: %s", root.Id, common.MaskSensitiveInfo(err.Error())))
		}
	}
}
