package service

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedCodingBudgetDelivery(t *testing.T, dialect string, used int64) (*model.User, *model.UserSubscription, model.CodingPlanSeat) {
	t.Helper()
	require.NoError(t, i18n.Init())
	dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
	if dialect != "sqlite" && dsn == "" {
		t.Skip("missing test DSN")
	}
	owner, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
	db := model.DB
	enabled, notify := common.QuotaRemindEnabled, codingPlanSeatBudgetNotifyFn
	common.QuotaRemindEnabled = true
	t.Cleanup(func() {
		common.QuotaRemindEnabled, codingPlanSeatBudgetNotifyFn = enabled, notify
	})
	owner.SetSetting(dto.UserSetting{Language: "en"})
	require.NoError(t, db.Model(owner).Update("setting", owner.Setting).Error)
	seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Name: "dev", Kind: "project", Status: "active", BudgetMode: "soft", BudgetQuota: 1000}
	require.NoError(t, db.Create(&seat).Error)
	require.NoError(t, db.Create(&model.CodingPlanSeatUsage{UserSubscriptionId: sub.Id, SeatId: seat.Id, SettledQuota: used}).Error)
	last, err := model.ScanCodingPlanSeatBudgetAlerts(0, 200)
	require.NoError(t, err)
	assert.Equal(t, seat.Id, last)
	return owner, sub, seat
}

func TestCodingPlanBudgetDelivery(t *testing.T) {
	owner, sub, seat := seedCodingBudgetDelivery(t, "sqlite", 960)
	var notices []dto.Notify
	codingPlanSeatBudgetNotifyFn = func(id int, _ string, _ dto.UserSetting, n dto.Notify) error {
		assert.Equal(t, owner.Id, id)
		assert.Equal(t, "coding_plan_seat_budget", n.Type)
		notices = append(notices, n)
		return nil
	}
	require.NoError(t, FlushCodingPlanSeatBudgetAlerts(0))
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0].Title, `"dev" reached 95%`)
	assert.Contains(t, notices[0].Content, "#"+strconv.Itoa(sub.Id)+" has used 96%")
	var rows []model.CodingPlanSeatBudgetAlert
	require.NoError(t, model.DB.Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, "sent", row.Status)
		assert.Positive(t, row.SentAt)
		assert.Zero(t, row.ClaimUntil)
	}
	require.NoError(t, model.DB.Model(&model.CodingPlanSeatUsage{}).Where("seat_id = ?", seat.Id).Update("reserved_quota", 40).Error)
	_, err := model.ScanCodingPlanSeatBudgetAlerts(0, 200)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, FlushCodingPlanSeatBudgetAlerts(50))
	}
	require.Len(t, notices, 2)
	assert.Contains(t, notices[1].Title, "100%")
}

func TestCodingPlanBudgetRevalidation(t *testing.T) {
	for _, tc := range []string{"site", "user", "disabled", "missing_owner", "retracted", "archived", "shared", "deleted", "next_cycle", "missing_sub"} {
		t.Run(tc, func(t *testing.T) {
			owner, sub, seat := seedCodingBudgetDelivery(t, "sqlite", 950)
			db := model.DB
			skip := true
			switch tc {
			case "site":
				common.QuotaRemindEnabled = false
			case "user":
				owner.SetSetting(dto.UserSetting{QuotaWarningEnabled: common.GetPointer(false)})
				require.NoError(t, db.Model(owner).Update("setting", owner.Setting).Error)
			case "disabled":
				require.NoError(t, db.Model(owner).Update("status", common.UserStatusDisabled).Error)
			case "missing_owner":
				require.NoError(t, db.Delete(owner).Error)
			default:
				skip = false
				switch tc {
				case "retracted":
					require.NoError(t, db.Model(&model.CodingPlanSeatUsage{}).Where("seat_id = ?", seat.Id).Update("settled_quota", 799).Error)
				case "archived":
					require.NoError(t, db.Model(&seat).Update("status", tc).Error)
				case "shared":
					require.NoError(t, db.Model(&seat).Update("budget_mode", tc).Error)
				case "deleted":
					require.NoError(t, db.Delete(&seat).Error)
				case "next_cycle":
					require.NoError(t, db.Model(sub).Update("start_time", sub.StartTime+1).Error)
				case "missing_sub":
					require.NoError(t, db.Delete(sub).Error)
				}
			}
			codingPlanSeatBudgetNotifyFn = func(int, string, dto.UserSetting, dto.Notify) error { t.Error("unexpected notice"); return nil }
			require.NoError(t, FlushCodingPlanSeatBudgetAlerts(50))
			common.QuotaRemindEnabled = true
			require.NoError(t, FlushCodingPlanSeatBudgetAlerts(50))
			var rows []model.CodingPlanSeatBudgetAlert
			require.NoError(t, db.Find(&rows).Error)
			if skip {
				require.Len(t, rows, 2)
				for _, r := range rows {
					assert.Equal(t, "skipped", r.Status)
					assert.Zero(t, r.ClaimUntil)
				}
			} else {
				assert.Empty(t, rows)
			}
		})
	}
}

func TestCodingPlanBudgetRetry(t *testing.T) {
	for _, recoverAfter := range []int{1, 5} {
		t.Run(strconv.Itoa(recoverAfter), func(t *testing.T) {
			seedCodingBudgetDelivery(t, "sqlite", 850)
			sendErr := errors.New(strings.Repeat("限", 300))
			calls := 0
			codingPlanSeatBudgetNotifyFn = func(int, string, dto.UserSetting, dto.Notify) error {
				calls++
				if calls <= recoverAfter {
					return sendErr
				}
				return nil
			}
			var a model.CodingPlanSeatBudgetAlert
			for i := range recoverAfter {
				now := common.GetTimestamp()
				require.ErrorIs(t, FlushCodingPlanSeatBudgetAlerts(10), sendErr)
				require.NoError(t, model.DB.First(&a).Error)
				assert.Equal(t, i+1, a.Attempts)
				assert.Zero(t, a.ClaimUntil)
				assert.Len(t, []rune(a.LastError), 255)
				if i == 4 {
					assert.Equal(t, "failed", a.Status)
					break
				}
				assert.Equal(t, "pending", a.Status)
				assert.GreaterOrEqual(t, a.NextRetryAt, now+(60<<i))
				require.NoError(t, FlushCodingPlanSeatBudgetAlerts(10))
				assert.Equal(t, i+1, calls)
				require.NoError(t, model.DB.Model(&a).Update("next_retry_at", 0).Error)
			}
			for range 2 {
				require.NoError(t, FlushCodingPlanSeatBudgetAlerts(10))
			}
			require.NoError(t, model.DB.First(&a).Error)
			if recoverAfter == 1 {
				assert.Equal(t, "sent", a.Status)
				assert.Empty(t, a.LastError)
				assert.Equal(t, 2, calls)
			} else {
				assert.Equal(t, 5, calls)
			}
		})
	}
}

func TestCodingPlanBudgetConcurrentFlushMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			seedCodingBudgetDelivery(t, dialect, 1200)
			var calls atomic.Int32
			codingPlanSeatBudgetNotifyFn = func(_ int, _ string, _ dto.UserSetting, n dto.Notify) error {
				calls.Add(1)
				assert.Contains(t, n.Title, "100%")
				assert.Contains(t, n.Content, "120%")
				return nil
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 2 {
				wg.Go(func() { <-start; assert.NoError(t, FlushCodingPlanSeatBudgetAlerts(50)) })
			}
			close(start)
			wg.Wait()
			assert.EqualValues(t, 1, calls.Load())
			var n int64
			require.NoError(t, model.DB.Model(&model.CodingPlanSeatBudgetAlert{}).Where("status = ? AND attempts = 1", "sent").Count(&n).Error)
			assert.EqualValues(t, 3, n)
		})
	}
}

func TestCodingPlanBudgetPartialRetractionAndIndependentRetries(t *testing.T) {
	_, sub, seat := seedCodingBudgetDelivery(t, "sqlite", 1200)
	db := model.DB
	require.NoError(t, db.Model(&model.CodingPlanSeatUsage{}).Where("seat_id = ?", seat.Id).Update("settled_quota", 925).Error)
	other := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Name: "ops", Kind: "service", Status: "active", BudgetMode: "enforced", BudgetQuota: 100}
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, db.Create(&model.CodingPlanSeatUsage{UserSubscriptionId: sub.Id, SeatId: other.Id, ReservedQuota: 81}).Error)
	_, err := model.ScanCodingPlanSeatBudgetAlerts(seat.Id, 200)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.CodingPlanSeatBudgetAlert{}).Where("seat_id = ?", other.Id).Update("claim_until", common.GetTimestamp()-1).Error)
	limited := errors.New("notification limit exceeded")
	var notices []string
	codingPlanSeatBudgetNotifyFn = func(_ int, _ string, _ dto.UserSetting, n dto.Notify) error {
		notices = append(notices, n.Title)
		if strings.Contains(n.Title, "dev") {
			assert.Contains(t, n.Content, "92%")
			return limited
		}
		return nil
	}
	require.ErrorIs(t, FlushCodingPlanSeatBudgetAlerts(50), limited)
	assert.Equal(t, []string{`Coding Plan group "dev" reached 80% of its budget`, `Coding Plan group "ops" reached 80% of its budget`}, notices)
	var rows []model.CodingPlanSeatBudgetAlert
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, "pending", rows[0].Status)
	assert.Equal(t, "sent", rows[1].Status)
}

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

func TestCodingPlanMaintenanceBudgetSwitch(t *testing.T) {
	_, _, seat := seedCodingBudgetDelivery(t, "sqlite", 800)
	db := model.DB
	initCodingPlanMaintenanceTestDB(t)
	before := codingPlanSeatBudgetCursor
	codingPlanSeatBudgetCursor = 0
	t.Cleanup(func() { codingPlanSeatBudgetCursor = before })
	calls := 0
	codingPlanSeatBudgetNotifyFn = func(_ int, _ string, _ dto.UserSetting, n dto.Notify) error {
		calls++
		assert.Contains(t, n.Title, "100%")
		return nil
	}
	require.NoError(t, db.Model(&model.CodingPlanSeatUsage{}).Where("seat_id = ?", seat.Id).Update("reserved_quota", 200).Error)
	assert.False(t, model.CodingPlanSeatBudgetAlertsEnabled())
	runCodingPlanMaintenance(1)
	var pending []model.CodingPlanSeatBudgetAlert
	require.NoError(t, db.Find(&pending).Error)
	require.Len(t, pending, 1)
	assert.Equal(t, "pending", pending[0].Status)
	assert.Zero(t, calls)
	require.NoError(t, model.SetOptionRaw("coding_plan_setting.seat_budget_alerts_enabled", "1"))
	runCodingPlanMaintenance(2)
	assert.Equal(t, 1, calls)
	assert.Equal(t, seat.Id, codingPlanSeatBudgetCursor)
	runCodingPlanMaintenance(3)
	assert.Zero(t, codingPlanSeatBudgetCursor)
	var count int64
	require.NoError(t, db.Model(&model.CodingPlanSeatBudgetAlert{}).Where("status = ?", "sent").Count(&count).Error)
	assert.EqualValues(t, 3, count)
}
