package service

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// 出账：把一个用户一个自然月的日志折成一份账单。
//
// 关键约束：金额只能在出账这一刻算一次，并连同 quota_per_unit 与结算汇率一起落库。
// 之后无论汇率怎么变，账单金额都不再变化 —— 这是账单区别于「用量报表」的地方。

const (
	billingZoneOffset = 8 * 3600 // Asia/Shanghai，无夏令时
	billingLineBatch  = 1000     // 每批写库行数
	billingDueDays    = 30       // 默认账期，后续可由合同覆盖
)

// BillingPeriodBounds 返回账期 [start, end) 的 Unix 秒。按东八区自然月切，
// 不能用 UTC，否则每月 1 日凌晨的账会错 8 小时。
func BillingPeriodBounds(period string) (int64, int64, error) {
	start, err := time.ParseInLocation("2006-01", period, time.FixedZone("CST", billingZoneOffset))
	if err != nil {
		return 0, 0, fmt.Errorf("invalid billing period %q, want YYYY-MM", period)
	}
	return start.Unix(), start.AddDate(0, 1, 0).Unix(), nil
}

// CurrentBillingPeriod 返回当前时刻所在的账期。
func CurrentBillingPeriod(now time.Time) string {
	return now.In(time.FixedZone("CST", billingZoneOffset)).Format("2006-01")
}

// BillingSnapshot 是一次出账用的计价口径。
type BillingSnapshot struct {
	QuotaPerUnit float64
	SettleRate   float64
	Currency     string
}

// CurrentBillingSnapshot 读取当前配置。调用方应在出账开始时取一次并贯穿整个过程，
// 避免中途被管理员改动导致同一份账单里两种汇率。
//
// 换算口径必须与日志、余额、定价页同源：那三处都由 QuotaDisplayType 决定
// （USD 直接除 QuotaPerUnit，CNY 再乘汇率）。出账若自己另挑一个汇率，就会得到
// 一份与任何页面都对不上的账单 —— 日志里每条请求的金额加起来是 A，账单却是 B。
func CurrentBillingSnapshot() BillingSnapshot {
	rate := 1.0
	currency := "USD"
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		currency = "CNY"
		rate = operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
	case operation_setting.QuotaDisplayTypeCustom:
		// 自定义币种没有 ISO 代码，前端会按「数字 + 符号」兜底渲染。
		currency = operation_setting.GetCurrencySymbol()
		rate = operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
	case operation_setting.QuotaDisplayTypeTokens:
		// 账单结算的是钱，不是 token：TOKENS 只影响控制台展示，不改变收款口径。
	}
	return BillingSnapshot{
		QuotaPerUnit: common.QuotaPerUnit,
		SettleRate:   rate,
		Currency:     currency,
	}
}

// AmountOf 把带符号的 quota 折成金额，保留 6 位小数。用字符串落库，避免浮点误差累积。
// 导出给 controller：账单页展示的金额必须与文件里的算法是同一个函数。
func (s BillingSnapshot) AmountOf(quota int64) string {
	if s.QuotaPerUnit == 0 {
		return "0.000000"
	}
	amount := float64(quota) / s.QuotaPerUnit * s.SettleRate
	return strconv.FormatFloat(amount, 'f', 6, 64)
}

// 日志里 other 的公开字段，账单只取缓存、任务与公开路由名。
// 不取 admin_info：那是运营侧视角，账单两个投影都不该带着它。
type billingLogOther struct {
	CacheTokens      int    `json:"cache_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
	TaskId           string `json:"task_id"`
	RequestPath      string `json:"request_path"`
}

type billingTotals struct {
	requests   int
	errors     int
	refunds    int
	quota      int64
	hasConsume bool
}

func ClosedBillingPeriodBounds(period string) (int64, int64, error) {
	start, end, err := BillingPeriodBounds(period)
	if err != nil {
		return 0, 0, err
	}
	if period >= CurrentBillingPeriod(time.Now()) {
		return 0, 0, common.NewMessage("Cannot issue a statement before the billing period ends.")
	}
	return start, end, nil
}

// 单实例内串行构建，防止直接调用者把另一个正在构建的账单当作中断现场。
var billingBuildMu sync.Mutex

// BuildBillingStatement 为 userId 生成 period 的账单。
//
// 幂等：同一 (period, user_id) 只允许一份；已发布或作废则原样返回，不重算。
// 未出账的当月不落库 —— 当月是实时聚合，没有快照可言。
func BuildBillingStatement(ctx context.Context, period string, userId int, username string, snapshot BillingSnapshot) (*model.BillingStatement, bool, error) {
	start, end, err := ClosedBillingPeriodBounds(period)
	if err != nil {
		return nil, false, err
	}

	if !billingActivity.TryRLock() {
		return nil, false, fmt.Errorf("log cleanup in progress")
	}
	defer billingActivity.RUnlock()
	if err := checkBillingInputs(ctx, period, start, end); err != nil {
		return nil, false, err
	}
	return buildBillingStatement(ctx, period, start, end, userId, username, snapshot)
}

func buildBillingStatement(ctx context.Context, period string, start, end int64, userId int, username string, snapshot BillingSnapshot) (*model.BillingStatement, bool, error) {
	billingBuildMu.Lock()
	defer billingBuildMu.Unlock()
	existing, found, err := model.FindBillingStatement(period, userId)
	if err != nil {
		return nil, false, err
	} else if found && existing.Status != model.BillingStatusBuilding {
		return existing, false, nil
	}

	retired, err := model.BillingStatementRetired(ctx, period, userId)
	if err != nil {
		return nil, false, err
	}
	if retired {
		return nil, false, model.ErrBillingStatementRetired
	}
	now := time.Now().Unix()
	statement := &model.BillingStatement{
		Period:       period,
		UserId:       userId,
		Username:     username,
		Status:       model.BillingStatusBuilding,
		TotalAmount:  "0",
		PeriodStart:  start,
		PeriodEnd:    end,
		IssuedAt:     now,
		DueAt:        end + billingDueDays*86400,
		Currency:     snapshot.Currency,
		QuotaPerUnit: snapshot.QuotaPerUnit,
		SettleRate:   snapshot.SettleRate,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if found {
		statement.Id = existing.Id
	}
	if err := statement.BeginBuild(ctx); err != nil {
		return nil, false, err
	}

	// 出账中途失败要把半份账单清掉，否则下次重跑会撞唯一键，用户也看不到完整数据。
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := statement.DiscardBuild(cleanup); err != nil {
			common.SysError(common.LogText("billing cleanup failed: statement=%d error=%s", statement.Id, err.Error()))
		}
	}()

	batch := make([]*model.BillingStatementLine, 0, billingLineBatch)
	totals := billingTotals{}
	var processed int64

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := model.InsertBillingStatementLinesContext(ctx, batch); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}

	consume := func(log *model.Log) error {
		line := billingLineFromLog(log, snapshot)
		line.StatementId = statement.Id
		line.UserId = userId
		batch = append(batch, line)
		processed++

		switch log.Type {
		case model.LogTypeConsume:
			totals.requests++
			totals.quota += line.Quota
			totals.hasConsume = true
		case model.LogTypeError:
			totals.requests++
			totals.errors++
		case model.LogTypeRefund:
			totals.refunds++
			totals.quota += line.Quota
		}

		if len(batch) >= billingLineBatch {
			return flush()
		}
		return nil
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if err := model.StreamUserLogsForBilling(ctx, userId, start, end, model.BillingLineFilter{}, consume); err != nil {
			return nil, false, err
		}
	} else {
		// SQL 日志可能与主库共用唯一连接。每页 Find 结束后才允许写入明细。
		var cursor model.BillingLineCursor
		for {
			page, err := model.ListUserLogsForBilling(ctx, userId, start, end, model.BillingLineFilter{}, cursor, model.BillingLinePageSizeMax)
			if err != nil {
				return nil, false, err
			}
			for _, log := range page {
				if err := consume(log); err != nil {
					return nil, false, err
				}
			}
			if len(page) < model.BillingLinePageSizeMax {
				break
			}
			cursor = model.BillingLineCursorFromLog(page[len(page)-1])
		}
	}
	if err := flush(); err != nil {
		return nil, false, err
	}

	sourceCount, err := model.CountUserLogsForBilling(ctx, userId, start, end)
	if err != nil {
		return nil, false, err
	}
	if sourceCount != processed {
		return nil, false, fmt.Errorf("billing source count %d differs from processed rows %d", sourceCount, processed)
	}
	statement.Requests = totals.requests
	statement.Errors = totals.errors
	statement.Refunds = totals.refunds
	statement.TotalQuota = totals.quota
	statement.TotalAmount = snapshot.AmountOf(totals.quota)
	statement.UpdatedAt = time.Now().Unix()
	if err := statement.Publish(ctx, processed); err != nil {
		return nil, false, err
	}

	committed = true
	return statement, true, nil
}

// billingLineFromLog 把一个日志折成账单行。金额在这一步定死并跟着行落库，
// 之后改汇率、改倍率都不再影响它。
//
// 出账（写入 statement_lines）与当月实时视图（直接读 logs）共用这一个转换，
// 两条路径的字段口径因此不可能漂移 —— 页面看到的当月数和下月出账后的数，
// 差别只在时间范围，不在算法。
func billingLineFromLog(log *model.Log, snapshot BillingSnapshot) *model.BillingStatementLine {
	var other billingLogOther
	if log.Other != "" {
		_ = common.UnmarshalJsonStr(log.Other, &other)
	}

	// 账单里统一用带符号的数：退款是负数。日志里退款存正数，
	// 下游不必再判断 type，加总即可。
	signedQuota := int64(log.Quota)
	switch log.Type {
	case model.LogTypeRefund:
		signedQuota = -signedQuota
	case model.LogTypeError:
		signedQuota = 0
	}

	// 输入 token 直接取日志里的 prompt_tokens，不做减法。
	// 上游口径不统一：OpenAI 系 prompt 含缓存，MiniMax / Anthropic 系 prompt 不含，
	// 而 other 里没有语义标记 —— 任何「prompt 减缓存」的推导都会对其中一家错
	// （出现在生产的表现是 2,316 行被减成负数后 clamp 成 0，凭空丢掉 139 万 token）。
	// 账单是日志的投影，列名按上游口径写。
	inputTokens := log.PromptTokens

	return &model.BillingStatementLine{
		RequestId:        log.RequestId,
		CreatedAt:        log.CreatedAt,
		Type:             log.Type,
		TokenName:        log.TokenName,
		ModelName:        log.ModelName,
		UseGroup:         log.Group,
		InputTokens:      inputTokens,
		CacheReadTokens:  other.CacheTokens,
		CacheWriteTokens: other.CacheWriteTokens,
		OutputTokens:     log.CompletionTokens,
		Endpoint:         other.RequestPath,
		Quota:            signedQuota,
		Amount:           snapshot.AmountOf(signedQuota),
		TaskId:           other.TaskId,
		UseTimeMs:        log.UseTimeMs,
	}
}
