package model

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// openCodingPlanMatrixDB 为 Coding Plan 集成测试打开指定方言的数据库。
//
// sqlite 用临时文件而不是 :memory:，避免单连接池与事务内非事务查询互相阻塞；
// mysql/postgres 通过 TEST_MYSQL_DSN / TEST_POSTGRES_DSN 指向的实例建独立前缀表，
// 测试结束删除这些表并恢复全局 DB / 方言。
func openCodingPlanMatrixDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		// 与 common/database.go 的默认 DSN 同步，读后写的并发事务在 BEGIN 时排队。
		driver = sqlite.Open(filepath.Join(t.TempDir(), "coding-plan-it.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	case "mysql":
		dsn := strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN"))
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		driver = mysql.Open(dsn)
	case "postgres":
		dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		driver = postgres.Open(dsn)
	default:
		t.Fatalf("unsupported dialect %q", dialect)
	}
	db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "coding_it_"}})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)

	previousDB := DB
	previousMain := common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	initCol()
	PurgeSubscriptionPlanCache()
	t.Cleanup(func() {
		_ = PurgeSubscriptionPlanCache()
		_ = db.Migrator().DropTable(
			&SystemTaskLock{}, &SystemTask{},
			&Task{}, &CodingPlanReservation{}, &CodingPlanGateCompensation{}, &CodingPlanGateEpoch{}, &CodingPlanGateRebuildOp{}, &CodingPlanGateCheck{},
			&CodingPlanUsageEvent{}, &CodingPlanLedgerBaseline{}, &CodingPlanSeatUsage{},
			&ApiduoInviteCode{},
			&ApiduoInviteBinding{},
			&ApiduoInvitePurchaseClaim{},
			&ApiduoInviteReward{},
			&SubscriptionPreConsumeRecord{},
			&SubscriptionOrder{},
			&UserSubscription{},
			&SubscriptionPlan{},
			&TaskBillingLogOutbox{}, &Log{}, &Channel{}, &AuditOutbox{}, &CodingPlanSeat{},
			&CodingPlanToken{},
			&TopUp{},
			&User{},
			&Option{},
		)
		DB = previousDB
		common.SetMainDatabaseType(previousMain)
		initCol()
		_ = sqlDB.Close()
	})

	var version string
	versionQuery := "SELECT version()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database version: %s", version)
	return db
}

func migrateCodingPlanMatrixTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(
		&Option{},
		&User{},
		&TopUp{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&SubscriptionOrder{},
		&SubscriptionPreConsumeRecord{},
		&TaskBillingLogOutbox{}, &Log{}, &Channel{}, &AuditOutbox{}, &CodingPlanSeat{},
		&CodingPlanToken{},
		&SystemTaskLock{}, &SystemTask{},
		&Task{}, &CodingPlanReservation{}, &CodingPlanGateCompensation{}, &CodingPlanGateEpoch{}, &CodingPlanGateRebuildOp{}, &CodingPlanGateCheck{},
		&CodingPlanUsageEvent{}, &CodingPlanLedgerBaseline{}, &CodingPlanSeatUsage{},
		&ApiduoInviteCode{},
		&ApiduoInviteBinding{},
		&ApiduoInvitePurchaseClaim{},
		&ApiduoInviteReward{},
	))
	require.NoError(t, EnsureCodingPlanSchema())
	require.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "execution_state"))
}

func codingPlanMatrixPlan(title string, maxPurchase int) *SubscriptionPlan {
	return &SubscriptionPlan{
		Title:                  title,
		Subtitle:               "For full-time coding",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
		MaxPurchasePerUser:     maxPurchase,
	}
}

func createCodingPlanMatrixUser(t *testing.T, username string, quota int) *User {
	t.Helper()
	user := &User{
		Username:    username,
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		Quota:       quota,
		AffCode:     "aff-" + username,
		AuthVersion: 1,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

func TestCodingPlanPurchaseFlowDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, SetCodingPlanEnabled(true))

			plan := codingPlanMatrixPlan("Pro", 1)
			require.NoError(t, db.Create(plan).Error)
			expectedQuota, err := calcSubscriptionBalanceQuota(plan.PriceAmount)
			require.NoError(t, err)
			require.Positive(t, expectedQuota)

			user := createCodingPlanMatrixUser(t, "matrix-balance-payer", expectedQuota*2)
			require.NoError(t, PurchaseSubscriptionWithBalance(user.Id, plan.Id))

			var reloaded User
			require.NoError(t, db.First(&reloaded, user.Id).Error)
			assert.Equal(t, expectedQuota*2-expectedQuota, reloaded.Quota, "余额购买应扣除计划价格对应额度")
			assert.Equal(t, "default", reloaded.Group, "Coding 计划不得修改用户全局分组")

			var subscriptions []UserSubscription
			require.NoError(t, db.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subscriptions).Error)
			require.Len(t, subscriptions, 1)
			sub := subscriptions[0]
			assert.True(t, sub.CodingEnabled)
			assert.Equal(t, plan.CodingProtocols, sub.CodingProtocols)
			assert.Equal(t, plan.CodingModelPrefixes, sub.CodingModelPrefixes)
			assert.EqualValues(t, 12, sub.CodingWindow5hQuota)
			assert.EqualValues(t, 45, sub.CodingWindowWeekQuota)
			assert.Equal(t, 4, sub.CodingConcurrencyLimit)
			assert.Equal(t, 4, sub.CodingTokenLimit)
			assert.Equal(t, "v1", sub.CodingVersion)
			assert.False(t, sub.AllowWalletOverflow)
			assert.Equal(t, "", sub.UpgradeGroup)
			assert.Equal(t, "", sub.DowngradeGroup)
			assert.Equal(t, "active", sub.Status)

			var orders []SubscriptionOrder
			require.NoError(t, db.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&orders).Error)
			require.Len(t, orders, 1)
			assert.Equal(t, common.TopUpStatusSuccess, orders[0].Status)
			assert.Equal(t, PaymentProviderBalance, orders[0].PaymentProvider)

			// 限购 1：已有生效订阅后再次购买被拒，且不重复扣款。
			err = PurchaseSubscriptionWithBalance(user.Id, plan.Id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Purchase limit for this plan has been reached")
			reloaded = User{}
			require.NoError(t, db.First(&reloaded, user.Id).Error)
			assert.Equal(t, expectedQuota, reloaded.Quota)

			// 全局开关关闭后不再接受新购。
			require.NoError(t, SetCodingPlanEnabled(false))
			other := createCodingPlanMatrixUser(t, "matrix-switch-off", expectedQuota)
			err = PurchaseSubscriptionWithBalance(other.Id, plan.Id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Coding Plan is not on sale right now.")
			reloaded = User{}
			require.NoError(t, db.First(&reloaded, other.Id).Error)
			assert.Equal(t, expectedQuota, reloaded.Quota)

			// 历史普通计划（非 Coding）即使开关打开也被拒。
			require.NoError(t, SetCodingPlanEnabled(true))
			legacy := &SubscriptionPlan{
				Title:         "Legacy",
				PriceAmount:   9.9,
				Currency:      "USD",
				DurationUnit:  SubscriptionDurationMonth,
				DurationValue: 1,
				TotalAmount:   1000,
				Enabled:       true,
			}
			require.NoError(t, db.Create(legacy).Error)
			err = PurchaseSubscriptionWithBalance(other.Id, legacy.Id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Only Coding Plan plans can be purchased")

			// 在途订单：开关关闭后仍允许 CompleteSubscriptionOrder 完成已有订单，且幂等。
			inflightPlan := codingPlanMatrixPlan("Flight", 0)
			require.NoError(t, db.Create(inflightPlan).Error)
			inflightUser := createCodingPlanMatrixUser(t, "matrix-inflight", 0)
			order := &SubscriptionOrder{
				UserId:          inflightUser.Id,
				PlanId:          inflightPlan.Id,
				Money:           inflightPlan.PriceAmount,
				TradeNo:         "matrix-inflight-order-1",
				PaymentMethod:   PaymentMethodStripe,
				PaymentProvider: PaymentProviderStripe,
				Status:          common.TopUpStatusPending,
			}
			require.NoError(t, order.Insert())
			require.NoError(t, SetCodingPlanEnabled(false))
			require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, `{"event":"checkout.completed"}`, PaymentProviderStripe, ""))
			require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, `{"event":"checkout.completed"}`, PaymentProviderStripe, ""))
			var inflightCount int64
			require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ? AND plan_id = ?", inflightUser.Id, inflightPlan.Id).Count(&inflightCount).Error)
			assert.EqualValues(t, 1, inflightCount, "幂等重放不得重复创建订阅")

			// 历史普通计划的在途订单按已付款履约：允许完成并创建订阅。
			legacyOrder := &SubscriptionOrder{
				UserId:          inflightUser.Id,
				PlanId:          legacy.Id,
				Money:           legacy.PriceAmount,
				TradeNo:         "matrix-legacy-order-1",
				PaymentMethod:   PaymentMethodStripe,
				PaymentProvider: PaymentProviderStripe,
				Status:          common.TopUpStatusPending,
			}
			require.NoError(t, legacyOrder.Insert())
			require.NoError(t, SetCodingPlanEnabled(true))
			require.NoError(t, CompleteSubscriptionOrder(legacyOrder.TradeNo, `{}`, PaymentProviderStripe, ""))
			var legacyCount int64
			require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ? AND plan_id = ?", inflightUser.Id, legacy.Id).Count(&legacyCount).Error)
			assert.EqualValues(t, 1, legacyCount, "在途旧普通计划订单必须创建订阅")
		})
	}
}

// 并发购买同一限购 1 的 Coding 计划：行锁 + 限购计数必须保证只有一笔成功。
func TestCodingPlanConcurrentPurchaseDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect == "sqlite" {
				t.Skip("SQLite 写串行化由单文件锁保证，并发语义以 MySQL/PostgreSQL 为准")
			}
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			require.NoError(t, SetCodingPlanEnabled(true))

			plan := codingPlanMatrixPlan("Flash", 1)
			require.NoError(t, db.Create(plan).Error)
			expectedQuota, err := calcSubscriptionBalanceQuota(plan.PriceAmount)
			require.NoError(t, err)
			user := createCodingPlanMatrixUser(t, "matrix-concurrent-payer", expectedQuota*3)

			const callers = 2
			errs := make([]error, callers)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range callers {
				wg.Add(1)
				go func(index int) {
					defer wg.Done()
					<-start
					errs[index] = PurchaseSubscriptionWithBalance(user.Id, plan.Id)
				}(i)
			}
			close(start)
			wg.Wait()

			successes := 0
			for _, purchaseErr := range errs {
				if purchaseErr == nil {
					successes++
				}
			}
			assert.Equal(t, 1, successes, "限购 1 的并发购买只允许一笔成功")
			var count int64
			require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			var reloaded User
			require.NoError(t, db.First(&reloaded, user.Id).Error)
			assert.Equal(t, expectedQuota*2, reloaded.Quota, "只允许扣一笔计划价格")
		})
	}
}

func assertCodingPlanGateUsage(t *testing.T, subscriptionId int, want5h int64, wantWeek int64, wantConcurrency int) {
	t.Helper()
	usage, err := GetCodingPlanGateUsage(subscriptionId, 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, want5h, usage.Window5hUsed)
	assert.EqualValues(t, wantWeek, usage.WindowWeekUsed)
	assert.Equal(t, wantConcurrency, usage.ConcurrencyActive)
}

// Coding 令牌预扣 / 结算 / 退款 / 补扣在三种数据库上的持久化行为；
// Redis 使用真实服务器（设置 TEST_REDIS_ADDR 时）或 miniredis。
type codingMatrixAdmissionFixture struct {
	sub  UserSubscription
	plan SubscriptionPlan
}

// seedCodingPlanMatrixAdmission 在当前方言 DB 上创建一条生效的 Coding Plan 订阅与对应计划，
// 并启用测试 Redis（TEST_REDIS_ADDR 时用真实服务器，否则 miniredis）。
func seedCodingPlanMatrixAdmission(t *testing.T, _ *gorm.DB) codingMatrixAdmissionFixture {
	t.Helper()
	useCodingAdmissionMiniRedis(t)
	now := GetDBTimestamp()
	plan := SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  300,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(&plan).Error)
	sub := UserSubscription{
		UserId:                 501,
		PlanId:                 plan.Id,
		AmountTotal:            120,
		StartTime:              now,
		EndTime:                now + 30*24*3600,
		Status:                 "active",
		CodingEnabled:          true,
		CodingProtocols:        plan.CodingProtocols,
		CodingModelPrefixes:    plan.CodingModelPrefixes,
		CodingWindow5hQuota:    plan.CodingWindow5hQuota,
		CodingWindowWeekQuota:  plan.CodingWindowWeekQuota,
		CodingConcurrencyLimit: plan.CodingConcurrencyLimit,
		CodingTokenLimit:       plan.CodingTokenLimit,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(&sub).Error)
	return codingMatrixAdmissionFixture{sub: sub, plan: plan}
}

func TestCodingPlanAdmissionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			fx := seedCodingPlanMatrixAdmission(t, db)
			sub := fx.sub
			sub.CodingWindow5hQuota = 100
			sub.CodingWindowWeekQuota = 300
			sub.CodingConcurrencyLimit = 2
			require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{
				"coding_window_5h_quota":   sub.CodingWindow5hQuota,
				"coding_window_week_quota": sub.CodingWindowWeekQuota,
				"coding_concurrency_limit": sub.CodingConcurrencyLimit,
			}).Error)
			fx.sub = sub

			// 预扣：月额度 + 幂等记录 + reservation + 窗口/并发占用。
			result, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "matrix-req-1", 20))
			require.NoError(t, err)
			assert.EqualValues(t, 20, result.AmountUsedAfter)
			assertCodingPlanGateUsage(t, fx.sub.Id, 20, 20, 1)

			var reloaded UserSubscription
			require.NoError(t, db.First(&reloaded, fx.sub.Id).Error)
			assert.EqualValues(t, 20, reloaded.AmountUsed)

			// 并发上限 2：第二个请求占满并发。
			second, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "matrix-req-2", 10))
			require.NoError(t, err)
			assert.EqualValues(t, 10, second.PreConsumed)
			assertCodingPlanGateUsage(t, fx.sub.Id, 30, 30, 2)

			// 第三个请求因并发已满被 429 拒绝，不修改月额度与窗口。
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "matrix-req-3", 5))
			assertCodingGateError(t, err, "coding_concurrency_exhausted", 429)
			assertCodingPlanGateUsage(t, fx.sub.Id, 30, 30, 2)
			require.NoError(t, db.First(&reloaded, fx.sub.Id).Error)
			assert.EqualValues(t, 30, reloaded.AmountUsed)

			// 结算 req-1：月额度差额 +5，reservation 置 settled，窗口放大，并发释放一个。

			require.NoError(t, SettleCodingPlanReservation("matrix-req-1", 5))
			assertCodingPlanGateUsage(t, fx.sub.Id, 35, 35, 1)
			reloaded = UserSubscription{}
			require.NoError(t, db.First(&reloaded, fx.sub.Id).Error)
			assert.EqualValues(t, 35, reloaded.AmountUsed)
			var reservation CodingPlanReservation
			require.NoError(t, db.Where("request_id = ?", "matrix-req-1").First(&reservation).Error)
			assert.Equal(t, CodingReservationStatusSettled, reservation.Status)
			assert.EqualValues(t, 25, reservation.SettledQuota)

			// 中途补扣 req-2 +10：reservation 的预留值与窗口同步放大，月额度同步增加。
			require.NoError(t, AdjustCodingPlanWindowUsage("matrix-req-2", 10))
			assertCodingPlanGateUsage(t, fx.sub.Id, 45, 45, 1)
			reservation = CodingPlanReservation{}
			require.NoError(t, db.Where("request_id = ?", "matrix-req-2").First(&reservation).Error)
			assert.EqualValues(t, 20, reservation.ReservedQuota)
			assert.EqualValues(t, 20, reservation.Window5hReserved)
			assert.EqualValues(t, 20, reservation.WindowWeekReserved)

			// 退款 req-2：补扣同步放大了预扣记录（10 → 20），月额度回冲完整预留 20
			// （生产路径里补扣同时已把月额度 +10，净额回到只扣实际用量）；窗口与并发全部释放，重复退款幂等。
			require.NoError(t, RefundCodingPlanSubscription("matrix-req-2"))
			require.NoError(t, RefundCodingPlanSubscription("matrix-req-2"))
			reloaded = UserSubscription{}
			require.NoError(t, db.First(&reloaded, fx.sub.Id).Error)
			assert.EqualValues(t, 25, reloaded.AmountUsed)
			require.NoError(t, ReconcileCodingPlanLedger(fx.sub.Id))
			assertCodingPlanGateUsage(t, fx.sub.Id, 25, 25, 0)
			reservation = CodingPlanReservation{}
			require.NoError(t, db.Where("request_id = ?", "matrix-req-2").First(&reservation).Error)
			assert.Equal(t, CodingReservationStatusRefunded, reservation.Status)

			// 幂等重放：同 requestId 同归属返回原预扣结果，不重复扣额度。
			replay, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "matrix-req-1", 20))
			require.NoError(t, err)
			assert.EqualValues(t, 20, replay.PreConsumed)
			reloaded = UserSubscription{}
			require.NoError(t, db.First(&reloaded, fx.sub.Id).Error)
			assert.EqualValues(t, 25, reloaded.AmountUsed)
			require.NoError(t, ReconcileCodingPlanLedger(fx.sub.Id))

			// 跨用户重放同一 requestId：拒绝且不改变任何额度。
			foreign := admissionRequest(fx.sub, "matrix-req-1", 20)
			foreign.UserId = fx.sub.UserId + 1
			_, err = PreConsumeCodingPlanSubscription(foreign)
			assertCodingGateError(t, err, "coding_invalid_quota", 400)
		})
	}
}

// createCodingMigrationDSN 准备一个空的隔离数据库用于验证真实迁移路径；
// sqlite 返回 "local" 与临时文件路径，mysql/postgres 建独立数据库并在清理时删除。
func createCodingMigrationDSN(t *testing.T, dialect string) (string, string) {
	t.Helper()
	switch dialect {
	case "sqlite":
		return "local", filepath.Join(t.TempDir(), "coding-migrate.db")
	case "mysql":
		base := strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN"))
		if base == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		cfg, err := sqlmysql.ParseDSN(base)
		require.NoError(t, err)
		require.Equal(t, "tcp", cfg.Net)
		name := fmt.Sprintf("newapi_coding_mig_%d", time.Now().UnixNano())
		adminCfg := *cfg
		adminCfg.DBName = ""
		adminDB, err := gorm.Open(mysql.Open(adminCfg.FormatDSN()), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, adminDB.Exec("CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error)
		if sqlDB, dbErr := adminDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		target := *cfg
		target.DBName = name
		t.Cleanup(func() {
			dropDB, err := gorm.Open(mysql.Open(adminCfg.FormatDSN()), &gorm.Config{})
			if err != nil {
				return
			}
			_ = dropDB.Exec("DROP DATABASE IF EXISTS " + name).Error
			if sqlDB, dbErr := dropDB.DB(); dbErr == nil {
				_ = sqlDB.Close()
			}
		})
		return target.FormatDSN(), ""
	case "postgres":
		base := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
		if base == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		parsed, err := url.Parse(base)
		require.NoError(t, err)
		name := fmt.Sprintf("newapi_coding_mig_%d", time.Now().UnixNano())
		adminDB, err := gorm.Open(postgres.Open(base), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, adminDB.Exec(`CREATE DATABASE "`+name+`"`).Error)
		if sqlDB, dbErr := adminDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		target := *parsed
		target.Path = "/" + name
		t.Cleanup(func() {
			dropDB, err := gorm.Open(postgres.Open(base), &gorm.Config{})
			if err != nil {
				return
			}
			_ = dropDB.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error
			if sqlDB, dbErr := dropDB.DB(); dbErr == nil {
				_ = sqlDB.Close()
			}
		})
		return target.String(), ""
	default:
		t.Fatalf("unsupported dialect %q", dialect)
		return "", ""
	}
}

func openCodingMigrationDB(t *testing.T, dialect string) {
	t.Helper()
	dsn, sqlitePath := createCodingMigrationDSN(t, dialect)
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousSQLitePath := common.IsMasterNode, common.SQLitePath
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode = true
	if dialect == "sqlite" {
		common.SQLitePath = sqlitePath
	}
	t.Cleanup(func() {
		if sqlDB, dbErr := DB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		DB, LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousMain)
		common.SetLogDatabaseType(previousLog)
		common.IsMasterNode, common.SQLitePath = previousMaster, previousSQLitePath
		initCol()
	})

	db, dbType, err := chooseDB("SQL_DSN", false)
	require.NoError(t, err)
	common.SetMainDatabaseType(dbType)
	common.SetLogDatabaseType(dbType)
	initCol()
	DB, LOG_DB = db, db
	if dbType == common.DatabaseTypeMySQL {
		require.NoError(t, checkMySQLChineseSupport(DB))
	}
}

func assertGateMigration(t *testing.T) {
	t.Helper()
	m := DB.Migrator()
	require.True(t, m.HasColumn(&Log{}, "task_event_key"))
	require.True(t, m.HasIndex(&Log{}, "idx_logs_task_event"))
	require.True(t, m.HasTable(&TaskBillingLogOutbox{}))
	for _, idx := range []string{"idx_tbl_due", "idx_tbl_task", "idx_tbl_retention", "idx_tbl_event"} {
		require.True(t, m.HasIndex(&TaskBillingLogOutbox{}, idx), idx)
	}
	require.True(t, m.HasTable(&CodingPlanLedgerBaseline{}))
	require.True(t, m.HasTable(&CodingPlanGateRebuildOp{}))
	require.True(t, m.HasIndex(&CodingPlanGateRebuildOp{}, "idx_cpgro_operation"))
	require.True(t, m.HasIndex(&CodingPlanGateRebuildOp{}, "idx_cpgro_lease"))
	require.True(t, m.HasIndex(&CodingPlanGateCompensation{}, "idx_cpgc_pending_age"))
	require.True(t, m.HasIndex(&CodingPlanReservation{}, "idx_cpr_sub_time"))
	require.True(t, m.HasIndex(&Task{}, "CodingRequestId"))
	require.True(t, m.HasColumn(&Task{}, "billing_pending_subscription_id"))
	require.True(t, m.HasIndex(&Task{}, "idx_task_pending_sub"))
	require.True(t, m.HasColumn(&CodingPlanGateCheck{}, "final_state"))
	require.True(t, m.HasIndex(&UserSubscription{}, "idx_sub_coding_enabled_id"))
	require.True(t, m.HasIndex(&UserSubscription{}, "idx_sub_coding_gate_recovery_id"))
	require.True(t, m.HasIndex(&CodingPlanReservation{}, "idx_cpr_status_sub"))
	require.True(t, m.HasIndex(&CodingPlanReservation{}, "idx_cpr_sub_gen_status_reserved"))
	require.True(t, m.HasIndex(&CodingPlanGateCompensation{}, "idx_cpgc_pending_sub"))
}

// 真实迁移路径（migrateDB）在空库上建表建列且可重复执行，Coding 相关模型与 FileObject 宽文本列在迁移后的库上可读写。
func TestCodingPlanMigrationDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openCodingMigrationDB(t, dialect)
			db := DB
			require.NoError(t, ensureUserQuotaColumns(DB, common.MainDatabaseType()))
			require.NoError(t, migrateDB())
			// 迁移必须可重复执行。
			require.NoError(t, migrateDB())

			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("migrated %s: %s", dialect, version)
			assertGateMigration(t)

			for _, model := range []any{
				&Option{}, &User{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionOrder{},
				&SubscriptionPreConsumeRecord{}, &TaskBillingLogOutbox{}, &AuditOutbox{}, &CodingPlanSeat{}, &CodingPlanToken{}, &CodingPlanReservation{}, &CodingPlanGateCompensation{}, &CodingPlanGateEpoch{}, &CodingPlanGateRebuildOp{}, &CodingPlanGateCheck{},
				&CodingPlanUsageEvent{}, &CodingPlanLedgerBaseline{}, &CodingPlanSeatUsage{},
				&FileObject{}, &ApiduoInviteCode{}, &ApiduoInviteBinding{}, &ApiduoInvitePurchaseClaim{}, &ApiduoInviteReward{},
			} {
				assert.True(t, db.Migrator().HasTable(model), "迁移后缺少表 %T", model)
			}
			codingColumns := []string{
				"coding_enabled", "coding_protocols", "coding_model_prefixes",
				"coding_window_5h_quota", "coding_window_week_quota", "coding_concurrency_limit",
				"coding_token_limit", "coding_team_seats", "coding_seat_token_limit", "coding_seat_concurrency_limit", "coding_allow_closing_buffer", "coding_closing_buffer_quota", "coding_version",
				"coding_window_short_seconds", "coding_window_long_seconds",
			}
			for _, column := range codingColumns {
				assert.True(t, db.Migrator().HasColumn(&SubscriptionPlan{}, column), "subscription_plans 缺列 %s", column)
				assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, column), "user_subscriptions 缺列 %s", column)
			}
			assert.True(t, db.Migrator().HasColumn(&Task{}, "billing_pending_target"))
			assert.True(t, db.Migrator().HasColumn(&Task{}, "billing_settle_revision"))
			assert.True(t, db.Migrator().HasIndex(&Task{}, "idx_tasks_pending_id"))
			assert.True(t, db.Migrator().HasColumn(&SubscriptionPlan{}, "coding_reset_limit"))
			assert.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "window_generation"))
			assert.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "execution_state"))
			assert.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "settlement_pending"))
			assert.True(t, db.Migrator().HasColumn(&CodingPlanReservation{}, "settlement_delta"))
			assert.True(t, db.Migrator().HasIndex(&CodingPlanReservation{}, "idx_cpr_pending_id"))
			assert.True(t, db.Migrator().HasIndex(&CodingPlanReservation{}, "idx_cpr_sub_gen_status_reserved"))
			assert.True(t, db.Migrator().HasColumn(&CodingPlanSeat{}, "concurrency_limit"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_window_generation"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_window_rev"))
			for _, column := range []string{"window_bucket", "window_rev", "window_generation", "window_sum", "credit_member", "short_millis", "long_millis"} {
				assert.True(t, db.Migrator().HasColumn(&CodingPlanGateCompensation{}, column), column)
			}
			assert.True(t, db.Migrator().HasIndex(&CodingPlanGateCompensation{}, "idx_cpgc_sub_rev"))
			assert.True(t, db.Migrator().HasIndex(&CodingPlanGateCompensation{}, "idx_cpgc_sub_pending"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_reset_total"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_reset_used"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_reset_pending"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_gate_recovery"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "coding_last_reset_at"))
			assert.True(t, db.Migrator().HasColumn(&UserSubscription{}, "allow_wallet_overflow"))

			// 迁移后的库上的读写冒烟：全局开关、计划/订阅快照、唯一索引。
			require.NoError(t, SetCodingPlanEnabled(true))
			value, found, err := GetOptionRaw(CodingPlanSwitchOptionKey)
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, "true", value)

			plan := codingPlanMatrixPlan("Pro", 0)
			require.NoError(t, db.Create(plan).Error)
			user := createCodingPlanMatrixUser(t, "migration-smoke-user", 0)
			// FileObject.inline_content 在三种数据库上都是可写的宽文本列：
			// 写入超过 64 KiB 的内容并读回，MySQL 靠 longtext 不截断，PostgreSQL/SQLite 用 text。
			largeInline := strings.Repeat("x", 70*1024)
			fileObject := &FileObject{
				GatewayId:     "file-apiduo-migration-smoke",
				UserId:        user.Id,
				Purpose:       "user_data",
				Filename:      "inline.txt",
				ContentKind:   FileContentKindText,
				InlineContent: LongText(largeInline),
			}
			require.NoError(t, db.Create(fileObject).Error)
			var loadedFileObject FileObject
			require.NoError(t, db.First(&loadedFileObject, fileObject.Id).Error)
			assert.Equal(t, largeInline, string(loadedFileObject.InlineContent))

			now := common.GetTimestamp()
			sub := &UserSubscription{
				UserId:                 user.Id,
				PlanId:                 plan.Id,
				AmountTotal:            120,
				StartTime:              now - 60,
				EndTime:                now + 3600,
				Status:                 "active",
				CodingEnabled:          true,
				CodingProtocols:        plan.CodingProtocols,
				CodingModelPrefixes:    plan.CodingModelPrefixes,
				CodingWindow5hQuota:    12,
				CodingWindowWeekQuota:  45,
				CodingConcurrencyLimit: 4,
				CodingTokenLimit:       4,
				CodingVersion:          "v1",
			}
			require.NoError(t, db.Create(sub).Error)
			active, err := GetActiveCodingUserSubscription(user.Id)
			require.NoError(t, err)
			require.NotNil(t, active)
			assert.Equal(t, sub.Id, active.Id)

			task := Task{TaskID: "migration-billing", UserId: user.Id, Quota: 21}
			require.NoError(t, db.Create(&task).Error)
			assert.Zero(t, task.BillingPendingTarget)
			require.NoError(t, MarkTaskPendingSettlement(&task, 35))

			record := &SubscriptionPreConsumeRecord{
				RequestId:          "migration-dup-request",
				UserId:             user.Id,
				UserSubscriptionId: sub.Id,
				PreConsumed:        1,
				Status:             "consumed",
			}
			require.NoError(t, db.Create(record).Error)
			duplicateErr := db.Create(&SubscriptionPreConsumeRecord{
				RequestId:          "migration-dup-request",
				UserId:             user.Id,
				UserSubscriptionId: sub.Id,
				PreConsumed:        1,
				Status:             "consumed",
			}).Error
			assert.Error(t, duplicateErr, "request_id 唯一索引必须在迁移后的库上生效")

			reservation := &CodingPlanReservation{
				RequestId:          "migration-reservation-request",
				UserId:             user.Id,
				UserSubscriptionId: sub.Id,
				TokenId:            7,
				Window5hReserved:   10,
				WindowWeekReserved: 10,
				ReservedQuota:      10,
				Status:             CodingReservationStatusReserved,
				ReservedAt:         now,
				UpdatedAt:          now,
			}
			require.NoError(t, db.Create(reservation).Error)
			var loaded CodingPlanReservation
			require.NoError(t, db.Where("request_id = ?", "migration-reservation-request").First(&loaded).Error)
			assert.EqualValues(t, 10, loaded.ReservedQuota)
			assert.Empty(t, loaded.ExecutionState)
			require.NoError(t, db.Model(&loaded).Update("updated_at", 1).Error)
			n, err := SweepStaleCodingPlanReservations(0, 1)
			require.NoError(t, err)
			assert.Zero(t, n)
			require.NoError(t, db.First(&loaded, loaded.Id).Error)
			assert.Equal(t, codingExecutionUncertain, loaded.ExecutionState)
			assert.Equal(t, CodingReservationStatusReserved, loaded.Status)
			// 有余额却没有事件时迁移不再代写 opening_balance：差异必须对账可见。
			require.NoError(t, db.Model(sub).Update("amount_used", 10).Error)
			for range 2 {
				require.NoError(t, migrateDB())
			}
			pending, err := ListPendingTaskSettlements(1)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, task.ID, pending[0].ID)
			assert.Equal(t, 35, pending[0].BillingPendingTarget)
			assert.Equal(t, 21, pending[0].Quota)
			var opening []CodingPlanUsageEvent
			require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Find(&opening).Error)
			assert.Empty(t, opening, "迁移不得为无事件的非零用量自动补写期初余额")
			require.ErrorContains(t, ReconcileCodingPlanLedger(sub.Id), "balance mismatch")
			require.NoError(t, db.Model(sub).Update("amount_used", 0).Error)
			require.NoError(t, ReconcileCodingPlanLedger(sub.Id))
			for _, index := range []string{"idx_cpue_sub_time", "idx_cpue_seat_time", "idx_cpue_req_rev"} {
				assert.True(t, db.Migrator().HasIndex(&CodingPlanUsageEvent{}, index))
			}
			opening = append(opening, CodingPlanUsageEvent{UserSubscriptionId: sub.Id, OwnerUserId: user.Id, EventType: "manual", EventKey: "manual-event-key", TotalDelta: 1})
			require.NoError(t, db.Create(&opening[0]).Error)
			opening[0].Id = 0
			require.Error(t, db.Create(&opening[0]).Error)
		})
	}
}

func TestCodingPlanRetentionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			now := common.GetTimestamp()
			old := now - 31*86400
			for i, stamp := range []int64{old, old, now, 0} {
				key := fmt.Sprint(i)
				require.NoError(t, db.Create(&CodingPlanGateCompensation{EventKey: key, ResolvedAt: stamp}).Error)
				require.NoError(t, db.Create(&TaskBillingLogOutbox{EventKey: key, Payload: "{}", DeliveredAt: stamp}).Error)
				require.NoError(t, db.Create(&AuditOutbox{EventId: key, Payload: "{}", DeliveredAt: stamp}).Error)
			}
			for _, tc := range []struct {
				table any
				prune func(int64, int) (int64, error)
				left  int64
				want  []int
			}{
				{&CodingPlanGateCompensation{}, PruneCodingPlanGateCompensations, 1, []int{3, 4}},
				{&TaskBillingLogOutbox{}, PruneTaskBillingLogOutbox, 1, []int{3, 4}},
				{&AuditOutbox{}, PruneAuditOutbox, 1, []int{3, 4}},
			} {
				n, err := tc.prune(30*86400, 1)
				require.NoError(t, err)
				assert.EqualValues(t, 1, n)
				n, err = tc.prune(0, 0)
				require.NoError(t, err)
				assert.Equal(t, tc.left, n)
				var ids []int
				require.NoError(t, db.Model(tc.table).Order("id").Pluck("id", &ids).Error)
				assert.Equal(t, tc.want, ids)
			}
		})
	}
}

func TestCodingPlanMaintenanceFairnessMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			ctx := t.Context()
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			var monitor CodingPlanQueueMonitor
			w, err := monitor.Read(ctx)
			require.NoError(t, err)
			require.Zero(t, w)
			empty, err := FlushCodingPlanGateCompensationsWithStats(ctx, 20)
			require.NoError(t, err)
			require.Zero(t, empty)
			var history []CodingPlanReservation
			var resolved []CodingPlanGateCompensation
			now := GetDBTimestamp()
			for i := range 2000 {
				id := fmt.Sprintf("history-%d", i)
				history = append(history, CodingPlanReservation{RequestId: id, Status: CodingReservationStatusSettled, UpdatedAt: now - 10000})
				resolved = append(resolved, CodingPlanGateCompensation{EventKey: id, Kind: gateReleaseConcurrency, ResolvedAt: now})
			}
			require.NoError(t, db.CreateInBatches(history, 200).Error)
			require.NoError(t, db.CreateInBatches(resolved, 200).Error)
			// The oldest row references a missing subscription and always fails the locked refund.
			bad := CodingPlanReservation{RequestId: "bad", UserSubscriptionId: 999999, ExecutionState: codingExecutionAdmitted, UpdatedAt: now - 10000}
			require.NoError(t, db.Create(&bad).Error)
			for _, id := range []string{"live", "orphan"} {
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 5))
				require.NoError(t, err)
			}
			require.NoError(t, BeginCodingPlanExecution("live"))
			require.NoError(t, db.Model(&CodingPlanReservation{}).Where("status = ?", CodingReservationStatusReserved).UpdateColumn("updated_at", bad.UpdatedAt).Error)
			probe := &gateSQLProbe{Interface: db.Logger}
			db.Logger = probe
			defer func() { db.Logger = probe.Interface }()
			var cursor CodingPlanSweepCursor
			page, err := cursor.Sweep(ctx, 0, 1, 1)
			require.NoError(t, err)
			assert.Equal(t, 1, page.Scanned)
			assert.Equal(t, 1, page.Failed)
			assert.Zero(t, page.Refunded)
			assert.GreaterOrEqual(t, page.OldestAge, int64(10000))
			require.Equal(t, bad.Id, cursor.ID)
			page, err = cursor.Sweep(ctx, 0, 1, 20)
			require.NoError(t, err)
			assert.Equal(t, 2, page.Scanned)
			assert.Equal(t, 1, page.Uncertain)
			assert.Equal(t, 1, page.Refunded)
			require.Zero(t, cursor)
			var live CodingPlanReservation
			require.NoError(t, db.Where("request_id = ?", "live").First(&live).Error)
			assert.Equal(t, codingExecutionUncertain, live.ExecutionState)
			assert.Equal(t, CodingReservationStatusReserved, live.Status)
			assertCodingPlanGateUsage(t, sub.Id, 5, 5, 1)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "another", 5))
			require.NoError(t, err)
			require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", "another").UpdateColumn("updated_at", bad.UpdatedAt+1).Error)
			page, err = cursor.Sweep(ctx, 0, 1, 20)
			require.NoError(t, err)
			assert.Equal(t, 2, page.Scanned)
			assert.Equal(t, 1, page.Failed)
			assert.Equal(t, 1, page.Refunded)
			assert.Zero(t, cursor)

			now = common.GetTimestamp()
			failed := CodingPlanGateCompensation{EventKey: "retry", Kind: gateReleaseConcurrency, Attempts: 2, NextRetryAt: now - 5, CreatedAt: now - 600, UserSubscriptionId: sub.Id}
			require.NoError(t, db.Create(&failed).Error)
			owner, err := holdCodingPlanGate(sub.Id)
			require.NoError(t, err)
			require.NoError(t, db.Model(&sub).UpdateColumns(map[string]any{"coding_gate_recovery": true, "updated_at": now - 123}).Error)
			w, err = monitor.Read(ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, w.Pending)
			assert.Equal(t, 1, w.Recovering)
			assert.Zero(t, w.OldestRecoveryObserved)
			monitor.recoveringSince[sub.Id] = now - 90
			w, err = monitor.Read(ctx)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, w.OldestRecoveryObserved, int64(90))
			assert.GreaterOrEqual(t, w.OldestPendingAge, int64(600))
			assert.GreaterOrEqual(t, w.OldestSubscriptionAge, int64(123))
			require.NoError(t, db.Create(&[]CodingPlanGateCompensation{
				{EventKey: "claimed", Kind: gateReleaseConcurrency, Attempts: 3, ClaimUntil: now + 600},
				{EventKey: "unsupported", Kind: "set_window", Attempts: 4},
			}).Error)
			for round := range 2 {
				fresh := make([]CodingPlanGateCompensation, 200)
				for i := range fresh {
					fresh[i] = CodingPlanGateCompensation{EventKey: fmt.Sprintf("fresh-%d-%d", round, i), Kind: gateReleaseConcurrency, UserSubscriptionId: sub.Id + 1}
				}
				require.NoError(t, db.Create(&fresh).Error)
				w, err = monitor.Read(ctx)
				require.NoError(t, err)
				assert.True(t, w.PendingLimited)
				assert.Equal(t, 201, w.Pending)
				start := common.GetTimestamp()
				stats, flushErr := FlushCodingPlanGateCompensationsWithStats(ctx, 20)
				assert.Equal(t, 20, stats.Flushed)
				assert.Equal(t, 1, stats.FailedRetry)
				assert.True(t, stats.DueLimited)
				assert.Equal(t, 22, stats.Due)
				assert.Equal(t, 1, stats.RetryDue)
				assert.Equal(t, 21, stats.FreshDue)
				assert.False(t, stats.RetryLimited)
				assert.True(t, stats.FreshLimited)
				require.NoError(t, db.First(&failed, failed.Id).Error)
				assert.Zero(t, failed.ClaimUntil)
				if round == 0 {
					require.Error(t, flushErr)
					assert.Equal(t, 19, stats.Resolved)
					assert.Equal(t, 1, stats.Failed)
					assert.Equal(t, 3, failed.Attempts)
					assert.Zero(t, failed.ResolvedAt)
					assert.NotEmpty(t, failed.LastError)
					assert.GreaterOrEqual(t, failed.NextRetryAt, start+60)
					unholdCodingPlanGate(sub.Id, owner)
					require.NoError(t, db.Model(&failed).UpdateColumn("next_retry_at", now-1).Error)
				} else {
					require.NoError(t, flushErr)
					assert.Equal(t, 20, stats.Resolved)
					assert.Zero(t, stats.Failed)
					assert.Equal(t, 4, failed.Attempts)
					assert.Positive(t, failed.ResolvedAt)
					assert.Empty(t, failed.LastError)
					assert.Zero(t, failed.NextRetryAt)
				}
			}
			var untouched []int
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("event_key IN ? AND resolved_at = 0", []string{"claimed", "unsupported"}).Order("id").Pluck("attempts", &untouched).Error)
			assert.Equal(t, []int{3, 4}, untouched)
			db.Logger = probe.Interface
			if dialect == "postgres" {
				table := db.NamingStrategy.TableName("UserSubscription")
				require.NoError(t, db.Exec("INSERT INTO "+table+" (coding_enabled) VALUES "+strings.Repeat("(false),", 1999)+"(false)").Error)
				require.NoError(t, db.Exec("ANALYZE "+table).Error)
			}
			explainCodingMaintenance(t, db, probe.queries)
		})
	}
}

func explainCodingMaintenance(t *testing.T, db *gorm.DB, queries []string) {
	t.Helper()
	prefix := "EXPLAIN "
	if db.Dialector.Name() == "sqlite" {
		prefix = "EXPLAIN QUERY PLAN "
	}
	for _, match := range []string{"GROUP BY user_subscription_id,", "ORDER BY next_retry_at, id LIMIT 100", "ORDER BY id LIMIT 10", "ORDER BY delivered_at, id", "ORDER BY updated_at, id", "attempts > 0 ORDER BY next_retry_at", "attempts = 0 ORDER BY next_retry_at", "resolved_at = 0 ORDER BY created_at LIMIT 201", "coding_gate_recovery = true ORDER BY id LIMIT 201"} {
		for _, query := range queries {
			if !strings.HasPrefix(query, "SELECT") || !strings.Contains(query, match) {
				continue
			}
			var plan []map[string]any
			require.NoError(t, db.Raw(prefix+query).Scan(&plan).Error)
			t.Logf("plan %s %v", match, plan)
			break
		}
	}
}

func TestCodingPlanMaintenanceLeaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			ctx := t.Context()
			var old CodingPlanMaintenanceLease
			for _, stage := range []string{"empty", "takeover"} {
				type result struct {
					lock     CodingPlanMaintenanceLease
					ok       bool
					previous string
					err      error
				}
				start, results := make(chan struct{}), make(chan result, 2)
				for _, owner := range []string{stage + "-a", stage + "-b"} {
					go func() {
						<-start
						l, ok, prev, err := AcquireCodingPlanMaintenanceLease(ctx, owner)
						results <- result{l, ok, prev, err}
					}()
				}
				close(start)
				a, b := <-results, <-results
				require.NoError(t, a.err)
				require.NoError(t, b.err)
				require.NotEqual(t, a.ok, b.ok)
				if !a.ok {
					a, b = b, a
				}
				assert.Equal(t, old.LockedBy, a.previous)
				assert.Equal(t, a.lock.TaskID, b.lock.TaskID)
				assert.Equal(t, a.lock.LockedBy, b.lock.LockedBy)
				require.Positive(t, a.lock.ExpiresIn)
				if stage == "takeover" {
					require.ErrorIs(t, old.Renew(ctx), ErrSystemTaskLockLost)
					require.ErrorIs(t, old.Release(ctx), ErrSystemTaskLockLost)
				}
				old = a.lock
				require.NoError(t, db.Model(&old.SystemTaskLock).UpdateColumn("locked_until", common.GetTimestamp()+10).Error)
				require.NoError(t, old.Renew(ctx))
				require.NoError(t, ExpireStaleSystemTaskLocks(common.GetTimestamp()+600))
				held, ok, _, err := AcquireCodingPlanMaintenanceLease(ctx, "follower")
				require.NoError(t, err)
				assert.False(t, ok)
				assert.Equal(t, old.TaskID, held.TaskID)
				assert.Greater(t, held.ExpiresIn, int64(10))
				if stage == "empty" {
					require.NoError(t, db.Model(&old.SystemTaskLock).UpdateColumn("locked_until", common.GetTimestamp()-1).Error)
					require.ErrorIs(t, old.Renew(ctx), ErrSystemTaskLockLost)
				}
			}
			require.NoError(t, old.Release(ctx))
			next, ok, _, err := AcquireCodingPlanMaintenanceLease(ctx, old.LockedBy)
			require.NoError(t, err)
			require.True(t, ok)
			require.NotEqual(t, old.TaskID, next.TaskID)
			assert.ErrorIs(t, old.Release(ctx), ErrSystemTaskLockLost)
			assert.ErrorIs(t, old.Renew(ctx), ErrSystemTaskLockLost)
			require.NoError(t, next.Release(ctx))
			got, err := GetCodingPlanMaintenanceLease(ctx)
			require.NoError(t, err)
			assert.Zero(t, got)
		})
	}
}

func TestCodingPlanMaintenanceDueMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			ctx := t.Context()
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			now := common.GetTimestamp()
			for _, limit := range []int{1, 2, 3, 200} {
				events := make([]CodingPlanGateCompensation, 2*(limit+1))
				for i := range events {
					events[i] = CodingPlanGateCompensation{EventKey: fmt.Sprintf("due-%d-%d", limit, i), Kind: gateReleaseConcurrency,
						UserSubscriptionId: sub.Id, Attempts: i % 2, CreatedAt: now}
				}
				events[len(events)-1].CreatedAt = now - 3600
				require.NoError(t, db.CreateInBatches(&events, 100).Error)
				var monitor CodingPlanQueueMonitor
				w, err := monitor.Read(ctx)
				require.NoError(t, err)
				assert.Equal(t, limit == 200, w.PendingLimited)
				assert.GreaterOrEqual(t, w.OldestPendingAge, int64(3600))
				stats, err := FlushCodingPlanGateCompensationsWithStats(ctx, limit)
				require.NoError(t, err)
				assert.Equal(t, limit+1, stats.RetryDue)
				assert.Equal(t, limit+1, stats.FreshDue)
				assert.True(t, stats.RetryLimited)
				assert.True(t, stats.FreshLimited)
				assert.True(t, stats.DueLimited)
				assert.Equal(t, 2*(limit+1), stats.Due)
				assert.Equal(t, limit, stats.Resolved)
				assert.Equal(t, (limit+3)/4, stats.FailedRetry)
				require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).Delete(&CodingPlanGateCompensation{}).Error)
			}
			event := CodingPlanGateCompensation{EventKey: "one", UserSubscriptionId: sub.Id, Attempts: 1, Kind: gateReleaseConcurrency}
			require.NoError(t, db.Create(&event).Error)
			var wg sync.WaitGroup
			var workers [2]CodingGateFlushStats
			for i := range workers {
				wg.Go(func() {
					stats, err := FlushCodingPlanGateCompensationsWithStats(ctx, 1)
					assert.NoError(t, err)
					assert.False(t, stats.RetryLimited || stats.FreshLimited || stats.DueLimited)
					assert.Equal(t, stats.RetryDue, stats.Due)
					assert.Zero(t, stats.FreshDue)
					workers[i] = stats
				})
			}
			wg.Wait()
			assert.Equal(t, 1, workers[0].Resolved+workers[1].Resolved)
			require.NoError(t, db.First(&event, event.Id).Error)
			assert.Equal(t, 2, event.Attempts)
		})
	}
}
