package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type webhookHitRecorder struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   []string
}

func (r *webhookHitRecorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hits...)
}

func (r *webhookHitRecorder) waitForHit(t *testing.T, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if len(r.paths()) > 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// setupQuotaNotifyEnv points the package-level notification path at a local
// webhook server and enables the low-balance reminder with a 1000 threshold.
func setupQuotaNotifyEnv(t *testing.T) *webhookHitRecorder {
	t.Helper()
	previousEnabled, previousThreshold := common.QuotaRemindEnabled, common.QuotaRemindThreshold
	previousLimit := constant.NotifyLimitCount
	previousClient, previousWorker := httpClient, system_setting.WorkerUrl
	previousRedis := common.RedisEnabled
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	recorder := &webhookHitRecorder{}
	recorder.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.hits = append(recorder.hits, r.URL.Path)
		recorder.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(func() {
		recorder.server.Close()
		common.QuotaRemindEnabled, common.QuotaRemindThreshold = previousEnabled, previousThreshold
		constant.NotifyLimitCount = previousLimit
		httpClient, system_setting.WorkerUrl = previousClient, previousWorker
		common.RedisEnabled = previousRedis
		*fetch = previousFetch
	})
	common.QuotaRemindEnabled = true
	common.QuotaRemindThreshold = 1000
	constant.NotifyLimitCount = 100
	common.RedisEnabled = false
	fetch.EnableSSRFProtection = false
	system_setting.WorkerUrl = ""
	httpClient = recorder.server.Client()
	return recorder
}

// setupQuotaNotifyWallets seeds the settled wallet balances the reminder reads
// after settlement (upstream walletQuotaReminderDue reads model.GetSettledUserQuota).
func setupQuotaNotifyWallets(t *testing.T, quotas map[int]int) {
	t.Helper()
	previousDB := model.DB
	previousBatch := common.BatchUpdateEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	// 提醒在 gopool goroutine 里读同一份余额：单连接保证内存库只有一份。
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	ids := make([]int, 0, len(quotas))
	for id, quota := range quotas {
		ids = append(ids, id)
		require.NoError(t, db.Create(&model.User{
			Id:       id,
			Username: fmt.Sprintf("notify-user-%d", id),
			Quota:    quota,
			Status:   common.UserStatusEnabled,
			Group:    "default",
		}).Error)
	}
	model.DB = db
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.BatchUpdateEnabled = previousBatch
		// 清实际 seed 过的用户标记，避免同进程重复执行时残留 latch。
		for _, id := range ids {
			_ = model.ClearWalletQuotaReminder(id)
		}
		_ = pool.Close()
	})
}

// The goroutine must hold its own copy of everything it sends: the caller is
// free to reuse or clear relayInfo as soon as the call returns, and that must
// not redirect or suppress the reminder.
func TestQuotaNotifyUsesSnapshotAfterSubmit(t *testing.T) {
	recorder := setupQuotaNotifyEnv(t)
	on := true
	setupQuotaNotifyWallets(t, map[int]int{7001: 900})
	info := &relaycommon.RelayInfo{
		UserId:    7001,
		UserEmail: "snapshot@example.com",
		UserSetting: dto.UserSetting{
			QuotaWarningEnabled: &on,
			NotifyType:          dto.NotifyTypeWebhook,
			WebhookUrl:          recorder.server.URL + "/original",
		},
	}

	// The settled wallet balance (900) is below the 1000 threshold, so a reminder is due.
	checkAndSendQuotaNotify(info)
	// Simulate the caller reusing the request object right after settlement.
	info.UserId = 9999
	info.UserEmail = "mutated@example.com"
	info.UserSetting = dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: recorder.server.URL + "/mutated",
	}

	require.True(t, recorder.waitForHit(t, 3*time.Second), "expected one webhook call")
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"/original"}, recorder.paths())
}

func TestSubscriptionQuotaNotifyUsesSnapshotAfterSubmit(t *testing.T) {
	recorder := setupQuotaNotifyEnv(t)
	on := true
	info := &relaycommon.RelayInfo{
		UserId:                                7002,
		UserEmail:                             "sub-snapshot@example.com",
		SubscriptionId:                        11,
		SubscriptionAmountTotal:               2000,
		SubscriptionAmountUsedAfterPreConsume: 1000,
		SubscriptionPreConsumed:               0,
		SubscriptionPostDelta:                 200,
		UserSetting: dto.UserSetting{
			QuotaWarningEnabled: &on,
			NotifyType:          dto.NotifyTypeWebhook,
			WebhookUrl:          recorder.server.URL + "/sub-original",
		},
	}

	// 1000 -> 800 crosses the 1000 threshold, so a reminder is due.
	checkAndSendSubscriptionQuotaNotify(info)
	info.UserSetting = dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: recorder.server.URL + "/sub-mutated",
	}

	require.True(t, recorder.waitForHit(t, 3*time.Second), "expected one webhook call")
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"/sub-original"}, recorder.paths())
}

// A balance that never drops below the threshold sends nothing: the gate now
// runs before any goroutine is submitted.
func TestQuotaNotifyGateSkipsWhenBalanceStaysAboveThreshold(t *testing.T) {
	recorder := setupQuotaNotifyEnv(t)
	on := true
	setupQuotaNotifyWallets(t, map[int]int{7003: 5000})
	info := &relaycommon.RelayInfo{
		UserId: 7003,
		UserSetting: dto.UserSetting{
			QuotaWarningEnabled: &on,
			NotifyType:          dto.NotifyTypeWebhook,
			WebhookUrl:          recorder.server.URL + "/should-not-fire",
		},
	}

	checkAndSendQuotaNotify(info)
	checkAndSendQuotaNotify(info)
	time.Sleep(150 * time.Millisecond)
	assert.Empty(t, recorder.paths())
}

func TestSubscriptionQuotaNotifyGuardsDoNotSend(t *testing.T) {
	recorder := setupQuotaNotifyEnv(t)
	on := true
	webhookSetting := dto.UserSetting{
		QuotaWarningEnabled: &on,
		NotifyType:          dto.NotifyTypeWebhook,
		WebhookUrl:          recorder.server.URL + "/guard",
	}

	checkAndSendSubscriptionQuotaNotify(nil)
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{})
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{
		UserId:                  7004,
		SubscriptionId:          0,
		SubscriptionAmountTotal: 2000,
		UserSetting:             webhookSetting,
	})
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{
		UserId:                  7005,
		SubscriptionId:          12,
		SubscriptionAmountTotal: 0,
		UserSetting:             webhookSetting,
	})

	time.Sleep(150 * time.Millisecond)
	assert.Empty(t, recorder.paths())
}
