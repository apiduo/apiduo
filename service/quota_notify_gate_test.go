package service

import (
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
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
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

// installQuotaNotifyTracker intercepts quotaNotifyAsyncWrap so each dispatched task
// registers wg.Add(1) SYNCHRONOUSLY on the caller goroutine (before gopool.Go runs)
// and signals wg.Done() in the closure's defer AFTER the real production closure returns.
// This gives an exact happens-before edge for global restoration with zero private logic copies.
func installQuotaNotifyTracker(t *testing.T) *sync.WaitGroup {
	t.Helper()
	wg := &sync.WaitGroup{}
	prev := quotaNotifyAsyncWrap
	quotaNotifyAsyncWrap = func(fn func()) func() {
		wg.Add(1)
		return func() {
			defer wg.Done()
			fn()
		}
	}
	t.Cleanup(func() {
		wg.Wait()
		quotaNotifyAsyncWrap = prev
	})
	return wg
}

func setupQuotaNotifyEnv(t *testing.T, wg *sync.WaitGroup) *webhookHitRecorder {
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
		// Exact completion barrier: all dispatched closures have returned.
		wg.Wait()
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

func setupQuotaNotifyWallets(t *testing.T, quotas map[int]int, wg *sync.WaitGroup) {
	t.Helper()
	previousDB := model.DB
	previousBatch := common.BatchUpdateEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	ids := make([]int, 0, len(quotas))
	for id, q := range quotas {
		ids = append(ids, id)
		require.NoError(t, db.Create(&model.User{
			Id: id, Username: "quota-notify-user", Password: "x", AffCode: "aff-quota",
			Status: common.UserStatusEnabled, Quota: q, Group: "default",
		}).Error)
	}
	model.DB = db
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		wg.Wait()
		model.DB = previousDB
		common.BatchUpdateEnabled = previousBatch
		for _, id := range ids {
			_ = model.ClearWalletQuotaReminder(id)
		}
		_ = pool.Close()
	})
}

func TestQuotaNotifyUsesSnapshotAfterSubmit(t *testing.T) {
	wg := installQuotaNotifyTracker(t)
	recorder := setupQuotaNotifyEnv(t, wg)
	setupQuotaNotifyWallets(t, map[int]int{42: 900}, wg)
	info := &relaycommon.RelayInfo{
		UserId: 42, UserEmail: "user42@example.com",
		UserSetting: dto.UserSetting{
			NotifyType: dto.NotifyTypeWebhook,
			WebhookUrl: recorder.server.URL + "/original",
		},
	}

	checkAndSendQuotaNotify(info)
	info.UserId = 9999
	info.UserEmail = "mutated@example.com"
	info.UserSetting = dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: recorder.server.URL + "/mutated",
	}

	require.True(t, recorder.waitForHit(t, 3*time.Second), "expected one webhook call")
	wg.Wait()
	assert.Equal(t, []string{"/original"}, recorder.paths())
}

func TestSubscriptionQuotaNotifyUsesSnapshotAfterSubmit(t *testing.T) {
	wg := installQuotaNotifyTracker(t)
	recorder := setupQuotaNotifyEnv(t, wg)
	info := &relaycommon.RelayInfo{
		UserId: 43, UserEmail: "sub@example.com",
		SubscriptionId: 11, SubscriptionAmountTotal: 5000,
		SubscriptionAmountUsedAfterPreConsume: 4200, SubscriptionPreConsumed: 900,
		UserSetting: dto.UserSetting{
			NotifyType: dto.NotifyTypeWebhook,
			WebhookUrl: recorder.server.URL + "/sub-original",
		},
	}

	checkAndSendSubscriptionQuotaNotify(info)
	info.UserSetting = dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: recorder.server.URL + "/sub-mutated",
	}

	require.True(t, recorder.waitForHit(t, 3*time.Second), "expected one webhook call")
	wg.Wait()
	assert.Equal(t, []string{"/sub-original"}, recorder.paths())
}

func TestQuotaNotifyGateSkipsWhenBalanceStaysAboveThreshold(t *testing.T) {
	wg := installQuotaNotifyTracker(t)
	recorder := setupQuotaNotifyEnv(t, wg)
	setupQuotaNotifyWallets(t, map[int]int{43: 5000}, wg)
	info := &relaycommon.RelayInfo{
		UserId: 43, UserEmail: "user43@example.com",
		UserSetting: dto.UserSetting{
			NotifyType: dto.NotifyTypeWebhook,
			WebhookUrl: recorder.server.URL + "/skip",
		},
	}

	checkAndSendQuotaNotify(info)
	checkAndSendQuotaNotify(info)
	wg.Wait()
	assert.Empty(t, recorder.paths())
}

func TestSubscriptionQuotaNotifyGuardsDoNotSend(t *testing.T) {
	wg := installQuotaNotifyTracker(t)
	recorder := setupQuotaNotifyEnv(t, wg)
	webhookSetting := dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: recorder.server.URL + "/guard",
	}

	checkAndSendSubscriptionQuotaNotify(nil)
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{})
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{
		UserId: 7004, SubscriptionId: 0, SubscriptionAmountTotal: 2000, UserSetting: webhookSetting,
	})
	checkAndSendSubscriptionQuotaNotify(&relaycommon.RelayInfo{
		UserId: 7005, SubscriptionId: 12, SubscriptionAmountTotal: 0, UserSetting: webhookSetting,
	})
	wg.Wait()
	assert.Empty(t, recorder.paths())
}
