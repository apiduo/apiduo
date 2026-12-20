package service

import (
	"errors"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func initCodingPlanMaintenanceTestDB(t *testing.T) {
	t.Helper()
	t.Setenv("LOG_SQL_DSN", "")
	prevMaster, prevLog, prevType := common.IsMasterNode, model.LOG_DB, common.LogDatabaseType()
	common.IsMasterNode = false
	t.Cleanup(func() {
		common.IsMasterNode, model.LOG_DB = prevMaster, prevLog
		common.SetLogDatabaseType(prevType)
	})
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Task{}))
}

func TestCodingPlanLedgerAlert(t *testing.T) {
	require.NoError(t, i18n.Init())
	_, sub := setupCodingPlanFundingTest(t)
	_, err := model.PreConsumeCodingPlanSubscription(model.CodingPlanAdmissionRequest{SubscriptionId: sub.Id, UserId: sub.UserId, RequestId: "audit", TokenId: 7, Amount: 12})
	require.NoError(t, err)
	require.NoError(t, model.SettleCodingPlanReservation("audit", 0))
	root := model.User{Username: "operator", AffCode: "operator", Email: "root@example.invalid", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	root.SetSetting(dto.UserSetting{Language: "zh-CN"})
	require.NoError(t, model.DB.Create(&root).Error)
	require.NoError(t, model.DB.Create(&model.User{Username: "off", AffCode: "off", Role: common.RoleRootUser, Status: common.UserStatusDisabled}).Error)
	prev, prevInterval := codingPlanLedgerNotifyFn, codingPlanLedgerAlertInterval
	t.Cleanup(func() {
		codingPlanLedgerNotifyFn = prev
		codingPlanLedgerAlertInterval = prevInterval
		clear(codingPlanLedgerAlerts)
		codingPlanLedgerCursor.Store(0)
	})
	var calls int
	codingPlanLedgerNotifyFn = func(id int, email string, _ dto.UserSetting, n dto.Notify) error {
		calls++
		assert.Equal(t, root.Id, id)
		assert.Equal(t, root.Email, email)
		assert.Equal(t, "coding_plan_ledger_alert", n.Type)
		assert.Contains(t, n.Title, "订阅 #"+strconv.Itoa(sub.Id))
		assert.Contains(t, n.Content, "17")
		assert.Contains(t, n.Content, "12")
		return errors.New("offline")
	}
	initCodingPlanMaintenanceTestDB(t)
	require.NoError(t, model.DB.Model(sub).Update("amount_used", 17).Error)
	runCodingPlanMaintenance(20)
	assert.Zero(t, calls)
	require.NoError(t, model.ApplyCodingPlanSettings(model.CodingPlanSettingsUpdate{LedgerAuditEnabled: common.GetPointer(true)}))
	runCodingPlanMaintenance(21)
	assert.Zero(t, calls)
	runCodingPlanMaintenance(40)
	assert.Equal(t, 1, calls)
	calls = 0
	for _, tc := range []struct{ used, mismatch, notices int }{{12, 0, 0}, {17, 1, 1}, {17, 1, 1}, {12, 0, 1}, {17, 1, 2}, {17, 1, 3}} {
		if tc.notices == 3 {
			codingPlanLedgerAlertInterval = 0
		}
		require.NoError(t, model.DB.Model(sub).Update("amount_used", tc.used).Error)
		checked, mismatch, err := ReconcileCodingPlanLedgerBatch(0)
		require.NoError(t, err)
		assert.Equal(t, 1, checked)
		assert.Equal(t, tc.mismatch, mismatch)
		assert.Equal(t, tc.notices, calls)
	}
}

func TestCodingPlanLedgerAuditRotation(t *testing.T) {
	_, sub := setupCodingPlanFundingTest(t)
	t.Cleanup(func() { clear(codingPlanLedgerAlerts); codingPlanLedgerCursor.Store(0) })
	for _, status := range []string{"expired", "cancelled", "active"} {
		next := *sub
		next.Id = 0
		next.Status = status
		next.CodingEnabled = status != "active"
		next.AmountUsed = 1
		require.NoError(t, model.DB.Create(&next).Error)
	}
	for _, want := range []int{0, 1, 1, 0} {
		n, mismatch, err := ReconcileCodingPlanLedgerBatch(1)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		assert.Equal(t, want, mismatch)
	}
}
