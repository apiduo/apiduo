package model

import (
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/sync/singleflight"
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

type usageCacheEntry struct {
	expires time.Time
	rows    []ModelUsageRow
	total   int64
}

var (
	usageCacheMu sync.RWMutex
	usageCache   = make(map[int]usageCacheEntry)
	usageFlights singleflight.Group
)

const usageCacheTTL = 3 * time.Minute

func cachedModelUsage(days int) (usageCacheEntry, bool) {
	usageCacheMu.RLock()
	entry := usageCache[days]
	usageCacheMu.RUnlock()
	return entry, time.Now().Before(entry.expires)
}

// GetModelUsage returns per-model traffic over the last `days` days, busiest
// first. The cached rows are shared across viewers and must remain read-only.
func GetModelUsage(days int) ([]ModelUsageRow, int64, error) {
	if days <= 0 {
		days = 7
	}
	if entry, ok := cachedModelUsage(days); ok {
		return entry.rows, entry.total, nil
	}

	value, err, _ := usageFlights.Do(strconv.Itoa(days), func() (any, error) {
		if entry, ok := cachedModelUsage(days); ok {
			return entry, nil
		}
		since := common.GetTimestamp() - int64(days)*86400
		var entry usageCacheEntry
		err := LOG_DB.Table(logQueryTableForORM()).Model(&Log{}).
			Select("model_name, COUNT(*) AS calls, COALESCE(SUM(prompt_tokens), 0) + COALESCE(SUM(completion_tokens), 0) AS tokens").
			Where("type = ? AND created_at >= ? AND model_name <> ''", LogTypeConsume, since).
			Group("model_name").
			Order("tokens DESC").
			Scan(&entry.rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range entry.rows {
			entry.total += row.Tokens
		}
		entry.expires = time.Now().Add(usageCacheTTL)
		usageCacheMu.Lock()
		usageCache[days] = entry
		usageCacheMu.Unlock()
		return entry, nil
	})
	if err != nil {
		return nil, 0, err
	}
	entry := value.(usageCacheEntry)
	return entry.rows, entry.total, nil
}
