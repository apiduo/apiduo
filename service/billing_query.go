package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// 账单的读取入口：一个账期一件事，已出账走快照、未出账走实时。
//
// 页面与导出共用这里，所以「当月看到的数」与「下月出账后的数」算法完全一致，
// 差别只在时间范围。判断是否存在出账快照只有这一处，避免两边各写一遍
// 「issued 才读明细」的条件后逐渐漂移。

// LoadBillingReport 返回某账期的账单视图。已有快照读快照，否则实时聚合。
func LoadBillingReport(ctx context.Context, period string, userId int, username string, snapshot BillingSnapshot, projection BillingProjection) (*BillingReport, error) {
	statement, found, err := model.FindBillingStatement(period, userId)
	if err != nil {
		return nil, err
	}
	if found && statement.IsIssued() {
		return LoadIssuedBillingReport(ctx, statement, projection)
	}
	return LoadDraftBillingReport(ctx, period, userId, username, snapshot, projection)
}

// 旧快照可能保留失败日志的原始额度，只校正读取结果。
func normalizeIssuedBillingLine(line *model.BillingStatementLine) *model.BillingStatementLine {
	if line.Type != model.LogTypeError {
		return line
	}
	normalized := *line
	normalized.Quota = 0
	normalized.Amount = "0.000000"
	return &normalized
}

// LoadBillingLinesPage 取一页明细。
//
// 多取一行只为了判断有没有下一页：这样前端拿到 next_cursor 为空就是真的到底，
// 不必再多发一次必然为空的请求。
func LoadBillingLinesPage(ctx context.Context, report *BillingReport, filter model.BillingLineFilter, cursor model.BillingLineCursor, limit int) ([]*model.BillingStatementLine, model.BillingLineCursor, error) {
	limit = NormalizeBillingLinePageSize(limit)
	var rows []*model.BillingStatementLine
	next := model.BillingLineCursor{}
	if report.IsDraft {
		statement := report.Statement
		if retired, err := model.BillingStatementRetired(ctx, statement.Period, statement.UserId); err != nil {
			return nil, next, err
		} else if retired {
			return nil, next, model.ErrBillingStatementRetired
		}
		start, end := statement.PeriodStart, statement.PeriodEnd
		logs, queryErr := model.ListUserLogsForBilling(ctx, statement.UserId, start, end, filter, cursor, limit+1)
		if queryErr != nil {
			return nil, model.BillingLineCursor{}, queryErr
		}
		snapshot := BillingSnapshot{
			QuotaPerUnit: statement.QuotaPerUnit,
			SettleRate:   statement.SettleRate,
			Currency:     statement.Currency,
		}
		rows = make([]*model.BillingStatementLine, 0, len(logs))
		for _, log := range logs {
			line := billingLineFromLog(log, snapshot)
			// 当月视图没有行 id（ClickHouse 那边恒为 0），游标取自原始日志：
			// ClickHouse 用请求号和事件键，其他库用自增 id。
			line.Id = log.Id
			rows = append(rows, line)
		}
		if len(rows) > limit {
			// 游标取「本页最后一行」，不是多取的那一行：从它之后继续读，
			// 多取的那一行正好是下一页的第一行。
			next = model.BillingLineCursorFromLog(logs[limit-1])
			rows = rows[:limit]
		}
	} else {
		if !report.Statement.IsIssued() {
			return nil, next, fmt.Errorf("billing statement is not issued")
		}
		var err error
		rows, err = model.ListBillingStatementLinesAfter(report.Statement.Id, filter, cursor, limit+1)
		if err != nil {
			return nil, model.BillingLineCursor{}, err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[len(rows)-1]
			next = model.BillingLineCursor{Valid: true, CreatedAt: last.CreatedAt, Id: last.Id}
		}
		for i, row := range rows {
			rows[i] = normalizeIssuedBillingLine(row)
		}
	}
	return rows, next, nil
}

// NormalizeBillingLinePageSize 把请求的页大小夹到合法区间。
//
// 不能写成「越界就回落到默认 50」：传 200 会被服务层多取一行变成 201，
// 一旦下游再按 <=200 判一次，用户拿到 50 行且 next_cursor 为空，
// 等于静默截断了整份明细。
func NormalizeBillingLinePageSize(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > model.BillingLinePageSizeMax {
		return model.BillingLinePageSizeMax
	}
	return limit
}

// ParseBillingLineCursor 解析前端回传的游标。格式不合法时回落到第一页，
// 而不是把它当成 0 时刻去扫全表。
//
// ClickHouse 使用 r2.<ts>.<event_key>.<request_id>，旧 r.<ts>.<request_id> 的请求号可含点。
// 普通日志和已出账明细使用 <ts>_<id>。
func ParseBillingLineCursor(value string) model.BillingLineCursor {
	if version, rest, ok := strings.Cut(value, "."); ok && (version == "r" || version == "r2") {
		createdAtPart, requestId, ok := strings.Cut(rest, ".")
		if !ok || requestId == "" {
			return model.BillingLineCursor{}
		}
		createdAt, err := strconv.ParseInt(createdAtPart, 10, 64)
		if err != nil || createdAt <= 0 {
			return model.BillingLineCursor{}
		}
		var eventKey uint64
		if version == "r2" {
			key, id, found := strings.Cut(requestId, ".")
			if !found || id == "" {
				return model.BillingLineCursor{}
			}
			eventKey, err = strconv.ParseUint(key, 10, 64)
			if err != nil || eventKey == 0 {
				return model.BillingLineCursor{}
			}
			requestId = id
		}
		return model.BillingLineCursor{Valid: true, CreatedAt: createdAt, RequestId: requestId, EventKey: eventKey}
	}
	createdAtPart, idPart, ok := strings.Cut(value, "_")
	if !ok {
		return model.BillingLineCursor{}
	}
	createdAt, err := strconv.ParseInt(createdAtPart, 10, 64)
	if err != nil || createdAt <= 0 {
		return model.BillingLineCursor{}
	}
	id, err := strconv.Atoi(idPart)
	if err != nil || id <= 0 {
		return model.BillingLineCursor{}
	}
	return model.BillingLineCursor{Valid: true, CreatedAt: createdAt, Id: id}
}

// FormatBillingLineCursor 是 ParseBillingLineCursor 的逆操作。
func FormatBillingLineCursor(cursor model.BillingLineCursor) string {
	if !cursor.Valid {
		return ""
	}
	if cursor.RequestId != "" {
		ts := strconv.FormatInt(cursor.CreatedAt, 10)
		if cursor.EventKey > 0 {
			return "r2." + ts + "." + strconv.FormatUint(cursor.EventKey, 10) + "." + cursor.RequestId
		}
		return "r." + ts + "." + cursor.RequestId
	}
	return strconv.FormatInt(cursor.CreatedAt, 10) + "_" + strconv.Itoa(cursor.Id)
}

// BillingUserSummaryRow 是管理员全站视图的一行：一个用户一个账期。
type BillingUserSummaryRow struct {
	UserId   int
	Username string
	Status   string
	Amount   string
	Quota    int64
	Requests int
	Errors   int
	Refunds  int
	IssuedAt int64
	DueAt    int64
	Currency string
	IsIssued bool
}

// LoadBillingUserSummaries 返回一个账期下所有用户的账单行。
//
// 已出账读快照；未出账（当月，或历史漏跑）按用户实时聚合，行上带 IsIssued=false。
// 管理员的全站视图因此不会因为「还没到 1 号」而空着 —— 那正是它最该能回答
// 「这个月谁用得多」的时候。
func LoadBillingUserSummaries(ctx context.Context, period, keyword string) ([]BillingUserSummaryRow, bool, error) {
	rows, draft, _, err := LoadBillingUserSummariesWithStatus(ctx, period, keyword)
	return rows, draft, err
}

func LoadBillingUserSummariesWithStatus(ctx context.Context, period, keyword string) ([]BillingUserSummaryRow, bool, bool, error) {
	statements, err := model.ListBillingStatementsByPeriod(period)
	if err != nil {
		return nil, false, false, err
	}
	issued := make(map[int]bool, len(statements))
	rows := make([]BillingUserSummaryRow, 0, len(statements))
	for _, statement := range statements {
		issued[statement.UserId] = true
		rows = append(rows, BillingUserSummaryRow{
			UserId:   statement.UserId,
			Username: statement.Username,
			Status:   statement.Status,
			Amount:   statement.TotalAmount,
			Quota:    statement.TotalQuota,
			Requests: statement.Requests,
			Errors:   statement.Errors,
			Refunds:  statement.Refunds,
			IssuedAt: statement.IssuedAt,
			DueAt:    statement.DueAt,
			Currency: statement.Currency,
			IsIssued: true,
		})
	}

	var receipts []model.BillingCompletionReceipt
	if err := model.DB.WithContext(ctx).Where("period = ? AND status IN ?", period, []string{model.BillingStatusIssued, model.BillingStatusPaid}).Find(&receipts).Error; err != nil {
		return nil, false, false, err
	}
	for _, r := range receipts {
		if issued[r.UserId] {
			continue
		}
		issued[r.UserId] = true
		rows = append(rows, BillingUserSummaryRow{UserId: r.UserId, Username: "user#" + strconv.Itoa(r.UserId), Status: model.BillingStatusRetired, Quota: r.TotalQuota, IssuedAt: r.IssuedAt, IsIssued: true})
	}
	start, end, err := BillingPeriodBounds(period)
	if err != nil {
		return nil, false, false, err
	}
	totals, err := model.SummarizeUserLogsByUser(ctx, start, end)
	if err != nil && len(issued) > 0 {
		common.SysError(common.LogText("Billing summaries incomplete for %s, live aggregation failed: %s", period, err.Error()))
		sortBillingUserRows(rows)
		return filterBillingUserRows(rows, keyword), false, true, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	userIds := make([]int, 0, len(totals))
	for _, total := range totals {
		if !issued[total.UserId] {
			userIds = append(userIds, total.UserId)
		}
	}
	names, err := model.BillingUsernames(userIds)
	if err != nil {
		// 用户名只影响展示：users 表查不到（迁移中、只读副本）就回落 user#id，
		// 不能让管理员的全站视图因此 500。
		names = map[int]string{}
	}

	snapshot := CurrentBillingSnapshot()
	for _, total := range totals {
		// 只有错误行的用户不出账：与 BuildBillingStatement 的候选集合一致。
		// 放在 Go 里过滤而不是 HAVING —— ClickHouse 对聚合表达式出现在
		// HAVING/ORDER BY 里很挑，几十行数据不值得为它冒一次方言风险。
		if issued[total.UserId] || total.Requests+total.Refunds == 0 {
			continue
		}
		username := names[total.UserId]
		if username == "" {
			username = "user#" + strconv.Itoa(total.UserId)
		}
		// 请求数含失败行，与账单头的口径一致：合计等于各行相加。
		rows = append(rows, BillingUserSummaryRow{
			UserId:   total.UserId,
			Username: username,
			Status:   model.BillingStatusDraft,
			Amount:   snapshot.AmountOf(total.Quota),
			Quota:    total.Quota,
			Requests: int(total.Requests + total.Errors),
			Errors:   int(total.Errors),
			Refunds:  int(total.Refunds),
			Currency: snapshot.Currency,
			IsIssued: false,
		})
	}
	sortBillingUserRows(rows)
	return filterBillingUserRows(rows, keyword), len(issued) == 0, len(issued) > 0 && len(rows) > len(issued), nil
}

// sortBillingUserRows 按金额倒序、用户 id 正序：运营先看谁贡献最多。
func sortBillingUserRows(rows []BillingUserSummaryRow) {
	slices.SortStableFunc(rows, func(a, b BillingUserSummaryRow) int {
		if a.Quota != b.Quota {
			if a.Quota > b.Quota {
				return -1
			}
			return 1
		}
		return a.UserId - b.UserId
	})
}

// filterBillingUserRows 支持用户名片段与完整用户 id。
// 两类关键词是运营最常用的两种找法：记得名字，或者手里只有 id。
func filterBillingUserRows(rows []BillingUserSummaryRow, keyword string) []BillingUserSummaryRow {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return rows
	}
	lower := strings.ToLower(keyword)
	matched := make([]BillingUserSummaryRow, 0, len(rows))
	for _, row := range rows {
		if strings.Contains(strings.ToLower(row.Username), lower) ||
			strconv.Itoa(row.UserId) == keyword {
			matched = append(matched, row)
		}
	}
	return matched
}
