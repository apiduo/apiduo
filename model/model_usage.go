package model

import (
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// ModelUsageRow is one model's traffic over the window, as the plaza shows it.
//
// Tokens is prompt + completion: callers compare "how much is this model used"
// across text and media, and a per-call count would rank a 200-token classifier
// above a 100K-token document run.
type ModelUsageRow struct {
	ModelName string `json:"model_name"`
	Tokens    int64  `json:"tokens"`
	Calls     int64  `json:"calls"`
}

// usageCache keeps the last aggregate for a few minutes. The query scans the
// ClickHouse log table, which is the largest table in the deployment; the plaza
// is a public page and must not turn every visitor into a scan.
var usageCache struct {
	mu         sync.Mutex
	expires    time.Time
	rows       []ModelUsageRow
	total      int64
	windowDays int
}

const usageCacheTTL = 3 * time.Minute

// GetModelUsage returns per-model traffic over the last `days` days, busiest
// first. Reading a failed ClickHouse must not break the plaza: the caller
// treats an error as "no popularity data" and keeps the default ordering.
func GetModelUsage(days int) ([]ModelUsageRow, int64, error) {
	if days <= 0 {
		days = 7
	}
	usageCache.mu.Lock()
	defer usageCache.mu.Unlock()
	now := time.Now()
	if usageCache.rows != nil && now.Before(usageCache.expires) && usageCache.windowDays == days {
		return usageCache.rows, usageCache.total, nil
	}

	since := common.GetTimestamp() - int64(days)*86400
	var rows []ModelUsageRow
	err := LOG_DB.Model(&Log{}).
		Select("model_name, COUNT(*) AS calls, SUM(prompt_tokens + completion_tokens) AS tokens").
		Where("created_at >= ? AND model_name <> ''", since).
		Group("model_name").
		Order("tokens DESC").
		Limit(500).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	var total int64
	for _, row := range rows {
		total += row.Tokens
	}
	usageCache.rows, usageCache.total, usageCache.expires = rows, total, now.Add(usageCacheTTL)
	usageCache.windowDays = days
	return rows, total, nil
}
