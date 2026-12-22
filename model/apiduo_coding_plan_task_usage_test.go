package model

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 终态差额结算同时调整月额度、Coding 窗口占用与 reservation.settled_quota，允许越过上限记账。
func TestCodingPlanTaskSettlementUpdatesWindowMonthlyAndReservation(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "task-req-1", 20))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("task-req-1", 0))

	ctx := common.RDB.Context()
	windowValue := func(key string) int64 {
		value, err := codingBucketAmount(t, key, bucketForRequest(t, "task-req-1"))
		if err == redis.Nil {
			return 0
		}
		require.NoError(t, err)
		return value
	}

	// 成功任务实际费用高于预扣：+10 → 月额度 30、双窗 30、settled_quota 30。
	task := &Task{TaskID: "task-req-1", UserId: fx.sub.UserId, Quota: 20, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: fx.sub.Id, Execution: &TaskExecutionSnapshot{RequestID: "task-req-1"}}}
	insertTask(t, task)
	delta, err := task.SettleQuota(ctx, 30)
	require.NoError(t, err)
	assert.Equal(t, 10, delta)
	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 30, sub.AmountUsed)
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 30, reservation.SettledQuota)
	assert.EqualValues(t, 30, windowValue(codingPlanWindowShortQuotaKey(fx.sub.Id)))
	assert.EqualValues(t, 30, windowValue(codingPlanWindowLongQuotaKey(fx.sub.Id)))
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 18000, 604800)
	require.NoError(t, err)
	assert.EqualValues(t, 30, usage.Window5hUsed)
	assert.EqualValues(t, 30, usage.WindowWeekUsed)

	// 部分退款：-5 → 月额度 25、双窗 25、settled_quota 25。
	delta, err = task.SettleQuota(ctx, 25)
	require.NoError(t, err)
	assert.Equal(t, -5, delta)
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 25, sub.AmountUsed)
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 25, reservation.SettledQuota)
	assert.EqualValues(t, 25, windowValue(codingPlanWindowShortQuotaKey(fx.sub.Id)))

	// 超额退款按 reservation 实际余额封顶。
	require.NoError(t, DB.Model(task).Update("quota", 100).Error)
	delta, err = task.SettleQuota(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, -100, delta)
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed)
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 0, reservation.SettledQuota)
	_, err = common.RDB.HGet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "task-req-1")).Result()
	assert.Error(t, err, "窗口占用归零后成员必须移除")
	_, err = common.RDB.HGet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), bucketForRequest(t, "task-req-1")).Result()
	assert.Error(t, err)

	// 普通订阅走任务差额路径，不写 Coding 事件。
	plain := UserSubscription{UserId: 502, AmountTotal: 100, AmountUsed: 10, Status: "active", StartTime: time.Now().Unix(), EndTime: time.Now().Unix() + 3600}
	require.NoError(t, DB.Create(&plain).Error)
	ordinary := &Task{TaskID: "plain", UserId: plain.UserId, Quota: 10, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: plain.Id}}
	insertTask(t, ordinary)
	delta, err = ordinary.SettleQuota(ctx, 15)
	require.NoError(t, err)
	assert.Equal(t, 5, delta)
	assert.EqualValues(t, 15, getSubscriptionResetSub(t, plain.Id).AmountUsed)
	var count int64
	require.NoError(t, DB.Model(&CodingPlanUsageEvent{}).Where("user_subscription_id = ?", plain.Id).Count(&count).Error)
	assert.Zero(t, count)
}

// 异步任务失败退款：除了月额度回冲，同时释放 5h/周窗口占用并回退 reservation.settled_quota。
func TestRefundFundingReleasesCodingPlanTaskWindow(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "task-refund-1", 20))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("task-refund-1", 0))

	task := &Task{
		TaskID:     "task-refund-1",
		UserId:     fx.sub.UserId,
		Status:     TaskStatusInProgress,
		Quota:      20,
		SubmitTime: time.Now().Unix(),
	}
	task.PrivateData.BillingSource = "subscription"
	task.PrivateData.SubscriptionId = fx.sub.Id
	task.PrivateData.Execution = &TaskExecutionSnapshot{RequestID: "task-refund-1"}
	insertTask(t, task)
	require.NoError(t, MarkTaskPendingSettlement(task, 25))
	require.NoError(t, task.RefundFunding(context.Background()))
	pending, err := ListPendingTaskSettlements(50)
	require.NoError(t, err)
	assert.Empty(t, pending)

	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed, "失败退款必须回冲月额度")
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "task-refund-1").First(&reservation).Error)
	assert.EqualValues(t, 0, reservation.SettledQuota, "reservation.settled_quota 同步归零")
	ctx := common.RDB.Context()
	_, err = common.RDB.HGet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "task-refund-1")).Result()
	assert.Error(t, err, "失败退款必须释放短窗占用")
	_, err = common.RDB.HGet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), bucketForRequest(t, "task-refund-1")).Result()
	assert.Error(t, err, "失败退款必须释放长窗占用")
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 18000, 604800)
	require.NoError(t, err)
	assert.Zero(t, usage.Window5hUsed)
	assert.Zero(t, usage.WindowWeekUsed)

	// 幂等：重复调用不再二次回冲。
	require.NoError(t, task.RefundFunding(context.Background()))
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed)
}

// 看板消耗按「消费 − 退款」取净额，补差日志不算新请求。
func TestGetCodingPlanUsageNetsTaskRefundsAndAdjustments(t *testing.T) {
	db := newCodingPlanUsageTestDB(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	fixCodingPlanUsageNow(t, now)
	ts := now.Unix()

	logs := []Log{
		// 普通同步请求：30。
		{UserId: 1, CreatedAt: ts - 5, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 30, RequestId: "u-1"},
		// 失败任务：提交时记 100，随后退款 100 → 净 0，但仍算一次调用请求。
		{UserId: 1, CreatedAt: ts - 4, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 100, RequestId: "t-1"},
		{UserId: 1, CreatedAt: ts - 3, Type: LogTypeRefund, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 100, RequestId: "t-1"},
		// 成功任务：预扣 60，结算补差 +40（带补差标记）→ 净 100，请求数仍只算 1 次。
		{UserId: 1, CreatedAt: ts - 2, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 60, RequestId: "t-2"},
		{UserId: 1, CreatedAt: ts - 1, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 40, RequestId: "t-2", CodingEventKind: 2, Other: `{"is_task":true,"task_billing_adjustment":true,"pre_consumed_quota":60,"actual_quota":100}`},
		// 其他分组/其他类型的日志仍不计入。
		{UserId: 1, CreatedAt: ts, Type: LogTypeConsume, Group: "default", ModelName: "gpt-5.4", Quota: 999, RequestId: "u-x"},
		{UserId: 1, CreatedAt: ts, Type: LogTypeRefund, Group: "default", ModelName: "gpt-5.4", Quota: 999, RequestId: "u-y"},
	}
	for i := range logs {
		require.NoError(t, db.Create(&logs[i]).Error)
	}

	usage, err := GetCodingPlanUsage(context.Background(), 1, 7, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 3, usage.Summary.Requests, "补差日志不算新请求，失败任务仍算 1 次")
	assert.EqualValues(t, 130, usage.Summary.Consumed, "失败任务净 0 + 成功任务净 100 + 普通 30")
	assert.EqualValues(t, ts-2, usage.Recent[0].CreatedAt, "最近调用按时间倒序且不含补差/退款行")

	require.Len(t, usage.Recent, 3, "最近调用只列原始消费行（不含补差与退款行）")
	for _, row := range usage.Recent {
		assert.NotEmpty(t, row.Model)
	}
	require.Len(t, usage.Models, 2)
	assert.Equal(t, "gpt-5.4", usage.Models[0].Model, "模型按净消耗降序")
	assert.EqualValues(t, 1, usage.Models[0].Requests)
	assert.EqualValues(t, 100, usage.Models[0].Consumed)
	assert.EqualValues(t, 2, usage.Models[1].Requests, "glm-5：普通请求 + 失败任务（仍算一次请求）")
	assert.EqualValues(t, 30, usage.Models[1].Consumed, "失败任务退款后净消耗为 0")
}

func TestCodingPlanTaskSettlementLogDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres", "clickhouse"} {
		t.Run(dialect, func(t *testing.T) {
			truncateTables(t)
			prev, prevType, prevPath := LOG_DB, common.LogDatabaseType(), common.SQLitePath
			t.Cleanup(func() { LOG_DB, common.SQLitePath = prev, prevPath; common.SetLogDatabaseType(prevType); initCol() })
			var dsn, name string
			if dialect == "clickhouse" {
				dsn = os.Getenv("TEST_CLICKHOUSE_DSN")
				if dsn == "" {
					t.Skip("TEST_CLICKHOUSE_DSN is not configured")
				}
				name = fmt.Sprintf("coding_task_logs_%d", time.Now().UnixNano())
				targetDSN := isolatedClickHouseLogTestDSN(t, dsn, name)
				admin, err := newClickHouseLogInserter(dsn)
				require.NoError(t, err)
				require.NoError(t, admin.conn.Exec(t.Context(), "CREATE DATABASE "+name))
				t.Cleanup(func() {
					assert.NoError(t, admin.conn.Exec(context.Background(), "DROP DATABASE "+name))
					_ = admin.Close()
				})
				dsn = targetDSN
			} else {
				dsn, common.SQLitePath = createCodingMigrationDSN(t, dialect)
			}
			t.Setenv("LOG_SQL_DSN", dsn)
			logDB, typ, err := chooseDB("LOG_SQL_DSN", true)
			require.NoError(t, err)
			sqlDB, err := logDB.DB()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
			common.SetLogDatabaseType(typ)
			initCol()
			LOG_DB = logDB
			if dialect == "clickhouse" {
				require.Equal(t, common.DatabaseTypeClickHouse, typ)
				requireClickHouseLogTestDatabase(t, logDB, name)
				for range 2 {
					require.NoError(t, migrateClickHouseLogDB())
				}
				var engine string
				require.NoError(t, logDB.Raw("SELECT engine FROM system.tables WHERE database=currentDatabase() AND name='logs'").Scan(&engine).Error)
				require.Equal(t, "ReplacingMergeTree", engine)
				t.Setenv("LOG_WRITER_ASYNC", "true")
				isolateLogWriter(t)
				require.NoError(t, StartLogWriter())
			} else {
				for range 2 {
					require.NoError(t, logDB.AutoMigrate(&Log{}))
				}
			}
			user := User{Username: "separate", Quota: 200}
			require.NoError(t, DB.Create(&user).Error)
			task := Task{UserId: user.Id, TaskID: "separate", Quota: 50}
			if dialect == "clickhouse" {
				task.BillingSettleRevision = time.Now().UnixNano()
			}
			require.NoError(t, DB.Create(&task).Error)
			delta, err := task.SettleQuotaWithLog(t.Context(), 60, common.NewMessage("difference"))
			require.NoError(t, err)
			assert.Equal(t, 10, delta)
			var row TaskBillingLogOutbox
			require.NoError(t, DB.Where("task_id = ?", task.ID).First(&row).Error)
			require.NoError(t, FlushTaskBillingLogs(t.Context(), 1))
			require.NoError(t, DB.First(&row, row.Id).Error)
			assert.Positive(t, row.DeliveredAt)
			require.NoError(t, DB.Model(&row).Update("delivered_at", 0).Error)
			require.NoError(t, FlushTaskBillingLogs(t.Context(), 1))
			var logs []Log
			require.NoError(t, logDB.Where("request_id = ?", row.EventKey).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, "difference", logs[0].Content)
			assert.Equal(t, 10, logs[0].Quota)
			assert.Equal(t, "separate", logs[0].Username)
			assert.Contains(t, logs[0].Other, "task_billing_adjustment")
			// A second log on this request must neither suppress nor replace the initial charge.
			origin := common.NewRequestId()
			submitted := Task{UserId: user.Id, TaskID: origin, Group: CodingPlanLogGroup, Quota: 60, Properties: Properties{OriginModelName: "model"}}
			submitted.PrivateData.Execution = &TaskExecutionSnapshot{RequestID: origin}
			submitted.PrivateData.CodingSeatId = 11
			submitted.PrivateData.CodingTokenId = 22
			submitted.PrivateData.SubscriptionId = 33
			require.NoError(t, submitted.Insert())
			var initial TaskBillingLogOutbox
			require.NoError(t, DB.Where("task_id = ?", submitted.ID).First(&initial).Error)
			var payload taskBillingPayload
			require.NoError(t, common.UnmarshalJsonStr(string(initial.Payload), &payload))
			require.NoError(t, logDB.Create(&Log{UserId: user.Id, RequestId: origin, Type: LogTypeError, CreatedAt: payload.Delta.CreatedAt}).Error)
			require.NoError(t, submitted.RefundFunding(t.Context()))
			amount, err := submitted.CompleteRefundWithReason(t.Context(), "rejected")
			require.NoError(t, err)
			require.Equal(t, 60, amount)
			for range 2 {
				require.NoError(t, DB.Model(&TaskBillingLogOutbox{}).Where("task_id = ?", submitted.ID).Update("delivered_at", 0).Error)
				require.NoError(t, FlushTaskBillingLogs(t.Context(), 10))
			}
			var first []Log
			require.NoError(t, logDB.Where("request_id = ? AND type = ?", origin, LogTypeConsume).Find(&first).Error)
			require.Len(t, first, 1)
			assert.Equal(t, 60, first[0].Quota)
			assert.Equal(t, 11, first[0].CodingSeatId)
			assert.Equal(t, origin, first[0].CodingOriginRequestId)
			var refund []Log
			require.NoError(t, logDB.Where("coding_origin_request_id = ? AND type = ?", origin, LogTypeRefund).Find(&refund).Error)
			require.Len(t, refund, 1)
			assert.Equal(t, 60, refund[0].Quota)
			assert.Contains(t, refund[0].Other, "rejected")
			usage, err := GetCodingPlanUsage(t.Context(), user.Id, 7, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 1, usage.Summary.Requests)
			assert.Zero(t, usage.Summary.Consumed)
		})
	}
}

func TestCodingPlanTaskSettlementPartialFallbackReplay(t *testing.T) {
	truncateTables(t)
	ctx := t.Context()
	user := User{Username: "fallback", Quota: 200}
	require.NoError(t, DB.Create(&user).Error)
	task := Task{TaskID: "fallback", UserId: user.Id, Quota: 100, BillingPendingTarget: 120, BillingSettlePending: true, BillingSettleRevision: 1}
	task.PrivateData.Settlement = &TaskSettlementEvidence{Revision: 1, Reason: common.NewMessage("fallback charged")}
	task.PrivateData.BillingContext = &TaskBillingContext{TieredSnapshot: &billingexpr.BillingSnapshot{ExprString: `u("tokens") > 0 ? tier("a", u("tokens")) : tier("b", 10)`}}
	require.NoError(t, DB.Create(&task).Error)
	bad := TaskBillingLogOutbox{EventKey: "broken", Payload: "{}", CreatedAt: common.GetTimestamp() - 300}
	require.NoError(t, DB.Create(&bad).Error)
	_, err := task.SettleQuota(ctx, 120)
	require.NoError(t, err)
	var intent TaskBillingLogOutbox
	require.NoError(t, DB.Where("task_id = ?", task.ID).First(&intent).Error)
	var payload taskBillingPayload
	require.NoError(t, common.UnmarshalJsonStr(string(intent.Payload), &payload))
	require.NotNil(t, payload.Fallback)
	require.NoError(t, LOG_DB.Create(payload.Fallback).Error)
	n, age, err := TaskBillingLogBacklog(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.GreaterOrEqual(t, age, int64(300))
	require.ErrorContains(t, FlushTaskBillingLogs(ctx, 2), "key mismatch")
	require.NoError(t, DB.First(&intent, intent.Id).Error)
	assert.Positive(t, intent.DeliveredAt)
	require.NoError(t, DB.First(&bad, bad.Id).Error)
	assert.Zero(t, bad.DeliveredAt)
	assert.Positive(t, bad.NextRetryAt)
	var logs []Log
	require.NoError(t, LOG_DB.Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, LogTypeSystem, logs[0].Type)
	assert.Equal(t, intent.EventKey+":fallback", logs[0].RequestId)
	assert.Contains(t, logs[0].Other, "tokens_missing")
	assert.Equal(t, LogTypeConsume, logs[1].Type)
	assert.Equal(t, 20, logs[1].Quota)
	assert.Equal(t, "fallback charged", logs[1].Content)
}

func TestCodingPlanTaskSettlementSwitchMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			ctx := t.Context()
			previous, options := LOG_DB, taskLogOptionsSnapshot()
			set := func(consume, export bool) {
				common.OptionMapRWMutex.Lock()
				common.LogConsumeEnabled, common.DataExportEnabled = consume, export
				common.OptionMapRWMutex.Unlock()
			}
			defer func() { LOG_DB = previous; set(options.consume, options.export) }()
			LOG_DB = nil
			set(false, true)
			user := User{Username: "private-user", Quota: 200}
			ch := Channel{Name: "private-channel"}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&ch).Error)
			task := Task{UserId: user.Id, ChannelId: ch.Id, Quota: 10, TaskID: "private-task", Properties: Properties{OriginModelName: "private-model"}}
			require.NoError(t, task.Insert())
			_, err := task.SettleQuota(ctx, 20)
			require.NoError(t, err)
			var count int64
			require.NoError(t, db.Model(&TaskBillingLogOutbox{}).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 20, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
			old := taskBillingPayload{Delta: Log{RequestId: "old"}, ConsumeDisabled: true}
			raw, err := common.Marshal(old)
			require.NoError(t, err)
			require.NoError(t, db.Create(&TaskBillingLogOutbox{EventKey: "old", Payload: LongText(raw)}).Error)
			require.NoError(t, FlushTaskBillingLogs(ctx, 1))
			task.BillingSettlePending, task.BillingPendingTarget = true, 25
			task.PrivateData.BillingContext = &TaskBillingContext{TieredSnapshot: &billingexpr.BillingSnapshot{ExprString: `u("tokens") > 0 ? tier("a", u("tokens")) : tier("b", 10)`}}
			task.PrivateData.Settlement = &TaskSettlementEvidence{Revision: task.BillingSettleRevision, Reason: common.NewMessage("private-reason")}
			require.NoError(t, db.Save(&task).Error)
			_, err = task.SettleQuota(ctx, 25)
			require.NoError(t, err)
			var audit TaskBillingLogOutbox
			require.NoError(t, db.Where("task_id = ?", task.ID).First(&audit).Error)
			for _, field := range []string{"private-user", "private-model", "private-reason", "expr_b64", "usage_facts", "token_name", "model_name", "username", "node_name"} {
				assert.NotContains(t, string(audit.Payload), field)
			}
			assert.Contains(t, string(audit.Payload), "tokens_missing")
			_, err = task.SettleQuota(ctx, 10)
			require.NoError(t, err)
			LOG_DB = db
			require.NoError(t, FlushTaskBillingLogs(ctx, 10))
			var logs []Log
			require.NoError(t, db.Order("id").Find(&logs).Error)
			require.Len(t, logs, 2)
			assert.Equal(t, LogTypeSystem, logs[0].Type)
			assert.Equal(t, LogTypeRefund, logs[1].Type)
			assert.Equal(t, 15, logs[1].Quota)
			// Neither valid configuration permits an exportable consume event.
			set(true, false)
			_, err = task.SettleQuota(ctx, 11)
			require.NoError(t, err)
			var wg sync.WaitGroup
			stop := make(chan struct{})
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					set(true, false)
					runtime.Gosched()
					set(false, true)
					runtime.Gosched()
				}
			})
			defer func() { close(stop); wg.Wait() }()
			for target := 12; target <= 16; target++ {
				_, err = task.SettleQuota(ctx, target)
				require.NoError(t, err)
			}
			var pending []TaskBillingLogOutbox
			require.NoError(t, db.Where("delivered_at = 0").Find(&pending).Error)
			require.NotEmpty(t, pending)
			for _, row := range pending {
				var p taskBillingPayload
				require.NoError(t, common.UnmarshalJsonStr(string(row.Payload), &p))
				assert.False(t, p.Export)
				assert.False(t, p.ConsumeDisabled)
				assert.Equal(t, 1, p.Delta.Quota)
			}
			require.NoError(t, db.First(&ch, ch.Id).Error)
			assert.EqualValues(t, 16, ch.UsedQuota)
		})
	}
}

func TestCodingPlanRetentionTaskLogCatchUpMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			old := common.GetTimestamp() - 31*86400
			rows := make([]TaskBillingLogOutbox, 1003)
			for i := range rows {
				rows[i] = TaskBillingLogOutbox{EventKey: fmt.Sprint(i), CreatedAt: old, DeliveredAt: old, Payload: "{}"}
			}
			rows[0].DeliveredAt = 0
			rows[1].DeliveredAt = common.GetTimestamp()
			require.NoError(t, db.CreateInBatches(rows, 100).Error)
			n, err := PruneDeliveredTaskLogs(t.Context())
			require.NoError(t, err)
			assert.EqualValues(t, 1001, n)
			var keys []string
			require.NoError(t, db.Model(&TaskBillingLogOutbox{}).Order("id").Pluck("event_key", &keys).Error)
			assert.Equal(t, []string{"0", "1"}, keys)

		})
	}
}

func BeginTaskBillingLogProducerForTest(at int64) func() {
	_, release := beginTaskLogProducer(Log{Type: LogTypeConsume, CreatedAt: at})
	return release
}

func TestBillingTaskProducerTransactions(t *testing.T) {
	db := newLogStatsTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}, &TaskBillingLogOutbox{}))
	old := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = old })
	user := User{Username: "producer", Quota: 100}
	require.NoError(t, db.Create(&user).Error)
	task := Task{UserId: user.Id, TaskID: "producer", Quota: 10}
	for _, op := range []string{"submit", "settle", "refund"} {
		if op == "refund" {
			task.PrivateData.FundingRefunded = true
			task.PrivateData.RefundPending = true
			require.NoError(t, db.Save(&task).Error)
		}
		for _, rollback := range []bool{true, false} {
			require.NoError(t, db.Callback().Create().After("gorm:create").Register("check_pending", func(tx *gorm.DB) {
				row, ok := tx.Statement.Dest.(*TaskBillingLogOutbox)
				if !ok {
					return
				}
				var payload taskBillingPayload
				require.NoError(t, common.UnmarshalJsonStr(string(row.Payload), &payload))
				at := payload.Delta.CreatedAt
				require.EqualValues(t, 1, CountInFlightTaskBillingLogs(at, at+1))
				if rollback {
					tx.AddError(fmt.Errorf("rollback %s", op))
				}
			}))
			var err error
			switch op {
			case "submit":
				task.ID = 0
				err = task.Insert()
			case "settle":
				_, err = task.SettleQuota(t.Context(), 20)
			case "refund":
				_, err = task.CompleteRefund(t.Context())
			}
			require.NoError(t, db.Callback().Create().Remove("check_pending"))
			if rollback {
				require.ErrorContains(t, err, "rollback "+op)
			} else {
				require.NoError(t, err)
			}
			require.Zero(t, CountInFlightTaskBillingLogs(0, time.Now().Unix()+1))
		}
	}
	var n int64
	require.NoError(t, db.Model(&TaskBillingLogOutbox{}).Count(&n).Error)
	assert.EqualValues(t, 3, n)
}

func TestBillingLateTaskEventMatchingAmountAndUser(t *testing.T) {
	db := newLogStatsTestDB(t)
	require.NoError(t, db.AutoMigrate(&TaskBillingLogOutbox{}, &BillingStatement{}, &BillingStatementLine{}))
	at := time.Date(2025, 11, 30, 23, 59, 59, 0, time.FixedZone("CST", 8*3600)).Unix()
	head := BillingStatement{UserId: 11, Period: "2025-11", Status: BillingStatusPaid}
	require.NoError(t, db.Create(&head).Error)
	entry := Log{UserId: 11, RequestId: "late", CreatedAt: at, Type: LogTypeConsume, Quota: 12}
	require.NoError(t, saveTaskLogIntent(db, 10, "task_initial:10", taskBillingPayload{Delta: entry, InitialRequestID: "late"}))
	require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 10), "late billing event for issued statement")
	var row TaskBillingLogOutbox
	require.NoError(t, db.First(&row).Error)
	require.Zero(t, row.DeliveredAt)
	require.Contains(t, row.LastError, "late billing event")
	var n int64
	require.NoError(t, db.Model(&Log{}).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, db.Create(&BillingStatementLine{StatementId: head.Id, UserId: 11, Quota: 12, CreatedAt: at, RequestId: "late", Type: LogTypeConsume}).Error)
	require.NoError(t, db.Model(&row).Update("next_retry_at", 0).Error)
	require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 10), "no unique identical source event")
	require.NoError(t, db.Create(&entry).Error)
	require.NoError(t, db.Model(&row).Update("next_retry_at", 0).Error)
	require.NoError(t, FlushTaskBillingLogs(t.Context(), 10))
	require.NoError(t, db.First(&row, row.Id).Error)
	assert.Positive(t, row.DeliveredAt)
	require.NoError(t, db.Model(&Log{}).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func TestBillingLateTaskEventRejectsMismatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind, user int
		quota      int64
		task       string
		lines      int
	}{
		{"wrong amount", LogTypeConsume, 11, 0, "one", 1},
		{"wrong user", LogTypeConsume, 12, 12, "one", 1},
		{"wrong task", LogTypeConsume, 11, 12, "two", 1},
		{"ambiguous", LogTypeConsume, 11, 12, "one", 2},
		{"unsigned refund", LogTypeRefund, 11, 12, "one", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newLogStatsTestDB(t)
			require.NoError(t, db.AutoMigrate(&TaskBillingLogOutbox{}, &BillingStatement{}, &BillingStatementLine{}))
			at := time.Date(2025, 11, 15, 0, 0, 0, 0, time.UTC).Unix()
			head := BillingStatement{UserId: 11, Period: "2025-11", Status: BillingStatusPaid}
			require.NoError(t, db.Create(&head).Error)
			entry := Log{UserId: 11, RequestId: "late", CreatedAt: at, Type: tc.kind, Quota: 12, Other: `{"task_id":"one"}`}
			require.NoError(t, saveTaskLogIntent(db, 10, "task_initial:10", taskBillingPayload{Delta: entry, InitialRequestID: "late"}))
			for range tc.lines {
				require.NoError(t, db.Create(&BillingStatementLine{StatementId: head.Id, UserId: tc.user, CreatedAt: at, RequestId: "late", Type: tc.kind, Quota: tc.quota, TaskId: tc.task}).Error)
			}
			require.ErrorContains(t, FlushTaskBillingLogs(t.Context(), 10), "no unique matching line")
			var row TaskBillingLogOutbox
			require.NoError(t, db.First(&row).Error)
			require.Zero(t, row.DeliveredAt)
			require.Contains(t, row.LastError, "late billing event")
			var n int64
			require.NoError(t, db.Model(&Log{}).Count(&n).Error)
			assert.Zero(t, n)
			if tc.kind == LogTypeRefund {
				require.NoError(t, db.Model(&BillingStatementLine{}).Where("statement_id = ?", head.Id).Update("quota", -12).Error)
				require.NoError(t, db.Create(&entry).Error)
				require.NoError(t, db.Model(&row).Update("next_retry_at", 0).Error)
				require.NoError(t, FlushTaskBillingLogs(t.Context(), 1))
				require.NoError(t, db.First(&row, row.Id).Error)
				require.Positive(t, row.DeliveredAt)
			}
		})
	}
}

func TestBillingLateSystemFallback(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		t.Run(fmt.Sprint("consume_disabled=", disabled), func(t *testing.T) {
			db := newLogStatsTestDB(t)
			require.NoError(t, db.AutoMigrate(&TaskBillingLogOutbox{}, &BillingStatement{}, &BillingStatementLine{}))
			head := BillingStatement{Period: "2025-11", UserId: 11, Status: BillingStatusIssued}
			require.NoError(t, db.Create(&head).Error)
			at := time.Date(2025, 11, 15, 0, 0, 0, 0, time.UTC).Unix()
			const key = "task_delta:10:1"
			p := taskBillingPayload{ConsumeDisabled: disabled, Delta: Log{RequestId: key}, Fallback: &Log{Type: LogTypeSystem, RequestId: key + ":fallback", UserId: 11, CreatedAt: at, Other: `{"usage_fallback":"tokens_missing"}`}}
			want := 1
			if !disabled {
				p.Delta = Log{UserId: 11, RequestId: key, CreatedAt: at, Type: LogTypeConsume, Quota: 12}
				require.NoError(t, db.Create(&BillingStatementLine{StatementId: head.Id, UserId: 11, CreatedAt: at, RequestId: key, Type: LogTypeConsume, Quota: 12}).Error)
				require.NoError(t, db.Create(&p.Delta).Error)
				want++
			}
			require.NoError(t, saveTaskLogIntent(db, 10, key, p))
			for range 2 {
				require.NoError(t, db.Model(&TaskBillingLogOutbox{}).Where("event_key = ?", key).Update("delivered_at", 0).Error)
				require.NoError(t, FlushTaskBillingLogs(t.Context(), 1))
				var row TaskBillingLogOutbox
				require.NoError(t, db.First(&row).Error)
				require.Positive(t, row.DeliveredAt)
			}
			var logs []Log
			require.NoError(t, db.Order("id desc").Find(&logs).Error)
			require.Len(t, logs, want)
			assert.Equal(t, LogTypeSystem, logs[0].Type)
			assert.Contains(t, logs[0].Other, "usage_fallback")
		})
	}
}

type pauseBillingMetadata struct {
	once          sync.Once
	ready, resume chan struct{}
}

func (p *pauseBillingMetadata) MarshalJSON() ([]byte, error) {
	p.once.Do(func() { close(p.ready); <-p.resume })
	return []byte("1"), nil
}

func TestBillingProducerDuringConstruction(t *testing.T) {
	for _, kind := range []string{"task", "ordinary", "refund"} {
		t.Run(kind, func(t *testing.T) {
			db := newLogStatsTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}, &TaskBillingLogOutbox{}))
			at := time.Date(2025, 11, 30, 23, 59, 59, 0, time.FixedZone("CST", 8*3600)).Unix()
			taskLogProducers.Lock()
			previous := taskLogProducers.now
			taskLogProducers.now = func() int64 { return at }
			taskLogProducers.Unlock()
			defer func() { taskLogProducers.Lock(); taskLogProducers.now = previous; taskLogProducers.Unlock() }()
			old, export := common.LogConsumeEnabled, common.DataExportEnabled
			common.LogConsumeEnabled, common.DataExportEnabled = true, false
			defer func() { common.LogConsumeEnabled, common.DataExportEnabled = old, export }()
			pause := &pauseBillingMetadata{ready: make(chan struct{}), resume: make(chan struct{})}
			other := NewLogOther()
			other.SetPublic("pause", pause)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/test", nil)
			c.Set(common.RequestIdKey, "late")
			done := make(chan context.Context, 1)
			go func() {
				params := RecordConsumeLogParams{Other: other, Quota: 12}
				switch kind {
				case "task":
					done <- WithTaskConsumption(c, 11, params)
					return
				case "ordinary":
					RecordConsumeLog(c, 11, params)
				case "refund":
					RecordTaskBillingLog(RecordTaskBillingLogParams{UserId: 11, LogType: LogTypeRefund, Quota: 12, Other: other})
				}
				done <- nil
			}()
			select {
			case <-pause.ready:
			case <-time.After(3 * time.Second):
				close(pause.resume)
				t.Fatal("log construction did not pause")
			}
			assert.EqualValues(t, 1, CountInFlightTaskBillingLogs(at, at+1))
			assert.ErrorIs(t, WaitTaskBillingLogProducersIdle(t.Context(), at, at+1, time.Millisecond), context.DeadlineExceeded)
			close(pause.resume)
			ctx := <-done
			if kind == "task" {
				require.EqualValues(t, 1, CountInFlightTaskBillingLogs(at, at+1))
				task := Task{UserId: 11, TaskID: "month-end", Quota: 12}
				require.NoError(t, task.InsertWithContext(ctx))
				n, err := CountPendingTaskBillingLogs(t.Context(), at, at+1)
				require.NoError(t, err)
				assert.EqualValues(t, 1, n)
			} else {
				var log Log
				require.NoError(t, db.First(&log).Error)
				assert.Equal(t, at, log.CreatedAt)
			}
			require.NoError(t, WaitTaskBillingLogProducersIdle(t.Context(), at, at+1, time.Second))
		})
	}
}

func TestBillingLateEventFrozenFields(t *testing.T) {
	db := newLogStatsTestDB(t)
	require.NoError(t, db.AutoMigrate(&TaskBillingLogOutbox{}, &BillingStatement{}, &BillingStatementLine{}))
	at := time.Date(2025, 11, 15, 0, 0, 0, 0, time.UTC).Unix()
	head := BillingStatement{UserId: 11, Period: "2025-11", Status: BillingStatusPaid}
	require.NoError(t, db.Create(&head).Error)
	entry := Log{UserId: 11, RequestId: "late", CreatedAt: at, Type: LogTypeConsume, Quota: 12, ModelName: "a", TokenName: "t", PromptTokens: 5, CompletionTokens: 3, Group: "vip", UseTimeMs: 42, Other: `{"task_id":"job","cache_tokens":2,"cache_write_tokens":1,"request_path":"/v1/test"}`}
	line := BillingStatementLine{StatementId: head.Id, UserId: 11, CreatedAt: at, RequestId: "late", Type: LogTypeConsume, Quota: 12, TaskId: "job", ModelName: "a", TokenName: "t", InputTokens: 5, OutputTokens: 3, UseGroup: "vip", UseTimeMs: 42, CacheReadTokens: 2, CacheWriteTokens: 1, Endpoint: "/v1/test"}
	require.NoError(t, db.Create(&line).Error)
	for _, change := range []func(*Log){
		func(l *Log) { l.ModelName = "b" }, func(l *Log) { l.TokenName = "" }, func(l *Log) { l.PromptTokens++ }, func(l *Log) { l.CompletionTokens++ }, func(l *Log) { l.Group = "" }, func(l *Log) { l.UseTimeMs++ }, func(l *Log) { l.Other = `{"task_id":"job"}` },
	} {
		altered := entry
		change(&altered)
		_, err := checkLateBillingEvent(t.Context(), &altered)
		require.ErrorContains(t, err, "metadata mismatch")
	}
	require.NoError(t, db.Create(&entry).Error)
	for _, change := range []func(*Log){
		func(l *Log) { l.ChannelId++ }, func(l *Log) { l.TokenId++ }, func(l *Log) { l.Content += "changed" },
		func(l *Log) { l.UpstreamRequestId += "changed" }, func(l *Log) { l.Other += " " },
	} {
		altered := entry
		change(&altered)
		_, err := checkLateBillingEvent(t.Context(), &altered)
		require.ErrorContains(t, err, "no unique identical source event")
	}
	billed, err := checkLateBillingEvent(t.Context(), &entry)
	require.NoError(t, err)
	require.True(t, billed)
}

func TestBillingProducerCancellationHandoff(t *testing.T) {
	for _, mode := range []string{"abandoned", "cancel-first", "transaction-first"} {
		t.Run(mode, func(t *testing.T) {
			db := newLogStatsTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}, &TaskBillingLogOutbox{}))
			old := common.LogConsumeEnabled
			common.LogConsumeEnabled = true
			t.Cleanup(func() { common.LogConsumeEnabled = old })
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/v1/test", nil)
			submission := WithTaskConsumption(c, 11, RecordConsumeLogParams{Other: NewLogOther(), Quota: 12})
			at := submission.Value(taskSubmissionKey{}).(taskSubmission).entry.CreatedAt
			require.EqualValues(t, 1, CountInFlightTaskBillingLogs(at, at+1))
			task := Task{UserId: 11, TaskID: "cancel", Quota: 12}
			if mode == "transaction-first" {
				started, resume := make(chan struct{}), make(chan struct{})
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("pause_handoff", func(tx *gorm.DB) {
					if tx.Statement.Table == "tasks" {
						close(started)
						<-resume
					}
				}))
				result := make(chan error, 1)
				go func() { result <- task.InsertWithContext(submission) }()
				select {
				case <-started:
				case err := <-result:
					t.Fatalf("transaction did not acquire producer: %v", err)
				}
				cancel()
				assert.ErrorIs(t, WaitTaskBillingLogProducersIdle(t.Context(), at, at+1, time.Millisecond), context.DeadlineExceeded)
				close(resume)
				require.Error(t, <-result)
			} else {
				cancel()
				require.NoError(t, WaitTaskBillingLogProducersIdle(t.Context(), at, at+1, time.Second))
				if mode == "cancel-first" {
					require.ErrorIs(t, task.InsertWithContext(submission), context.Canceled)
				}
			}
			require.NoError(t, WaitTaskBillingLogProducersIdle(t.Context(), at, at+1, time.Second))
			assert.Zero(t, CountInFlightTaskBillingLogs(at, at+1))
		})
	}
}
