package model

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	ModelLifecycleIdleScanStatusOptionKey = "model_lifecycle_idle_scan_status"
	lifecycleScanTaskType                 = "model_lifecycle_scan"
	lifecycleScanLease                    = 5 * time.Minute
)

var lifecycleScanMu sync.Mutex

type ModelIdleUsageRow struct {
	ModelName  string
	LastUsedAt int64
	Calls      int64
}

func GetModelIdleUsageSince(since int64) ([]ModelIdleUsageRow, error) {
	return modelIdleUsageSince(context.Background(), since)
}

func modelIdleUsageSince(ctx context.Context, since int64) ([]ModelIdleUsageRow, error) {
	if LOG_DB == nil {
		return nil, errors.New("log database unavailable")
	}
	var rows []ModelIdleUsageRow
	err := LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Model(&Log{}).
		Select("model_name, MAX(created_at) AS last_used_at, COUNT(*) AS calls").
		Where("type = ? AND created_at >= ? AND model_name <> ''", LogTypeConsume, since).
		Group("model_name").Scan(&rows).Error
	return rows, err
}

type ModelLifecycleScanResult struct {
	At            int64  `json:"at"`
	TotalCalls    int64  `json:"total_calls"`
	ActiveModels  int    `json:"active_models"`
	UpdatedModels int    `json:"updated_models"`
	Skipped       string `json:"skipped,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
}

func GetModelLifecycleScanStatus() (status ModelLifecycleScanResult, rawFound bool, scanAt int64, trackingReady bool) {
	raw, rawFound, err := GetOptionRaw(ModelLifecycleIdleScanStatusOptionKey)
	if err == nil && rawFound {
		if err := common.UnmarshalJsonStr(raw, &status); err != nil {
			status = ModelLifecycleScanResult{}
		}
	}
	if value, found, err := GetOptionRaw(ModelLifecycleIdleScanAtOptionKey); err == nil && found {
		if at, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
			scanAt = at
		}
	}
	return status, rawFound, scanAt, lifecycleTrackingReady(scanAt, time.Now())
}

func RunModelLifecycleIdleScan(ctx context.Context) (ModelLifecycleScanResult, error) {
	start := time.Now()
	result := ModelLifecycleScanResult{At: start.Unix()}
	if !lifecycleScanMu.TryLock() {
		result.Skipped = "locked"
		return result, nil
	}
	defer lifecycleScanMu.Unlock()
	taskID, owner := common.GetUUID(), common.GetUUID()
	until := start.Add(lifecycleScanLease)
	acquired, _, err := acquireSystemTaskLock(lifecycleScanTaskType, taskID, owner, result.At, until.Unix())
	if err != nil || !acquired {
		result.Skipped = "locked"
		if err != nil {
			common.SysError(common.LogText("model lifecycle scan lock failed: %v", err))
		}
		return result, nil
	}
	defer func() {
		if err := ReleaseSystemTaskLock(taskID, owner); err != nil {
			common.SysError(common.LogText("model lifecycle scan unlock failed: %v", err))
		}
	}()

	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	rows, err := modelIdleUsageSince(ctx, result.At-30*86400)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		result.TotalCalls += row.Calls
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if result.TotalCalls == 0 {
		result.Skipped = "no_traffic"
		common.SysError(common.LogText("model lifecycle scan skipped: no consumption in the last 30 days"))
	} else {
		active, updated, err := applyModelIdleUsage(DB.WithContext(ctx), rows)
		if err != nil {
			return result, err
		}
		result.ActiveModels, result.UpdatedModels = active, updated
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := saveLifecycleOption(ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(result.At, 10)); err != nil {
			return result, err
		}
		defer InvalidatePricingCache()
	}
	result.DurationMs = time.Since(start).Milliseconds()
	raw, err := common.Marshal(result)
	if err != nil {
		return result, err
	}
	return result, saveLifecycleOption(ModelLifecycleIdleScanStatusOptionKey, string(raw))
}

func applyModelIdleUsage(db *gorm.DB, rows []ModelIdleUsageRow) (int, int, error) {
	var models []Model
	if err := db.Select("id", "model_name", "alias_of").Find(&models).Error; err != nil {
		return 0, 0, err
	}
	byName := make(map[string]*Model, len(models))
	for i := range models {
		byName[models[i].ModelName] = &models[i]
	}
	usage := make(map[int]ModelIdleUsageRow)
	for _, row := range rows {
		for _, name := range lifecycleCandidates(row.ModelName) {
			m := byName[name]
			if name == "" || m == nil {
				continue
			}
			if main := byName[m.AliasOf]; m.AliasOf != "" && main != nil && main.AliasOf == "" {
				m = main
			}
			total := usage[m.Id]
			total.ModelName = m.ModelName
			total.LastUsedAt = max(total.LastUsedAt, row.LastUsedAt)
			total.Calls += row.Calls
			usage[m.Id] = total
			break
		}
	}

	updated := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		for ids := range slices.Chunk(slices.Sorted(maps.Keys(usage)), 100) {
			var expr strings.Builder
			expr.WriteString("CASE id")
			args := make([]any, 0, 2*len(ids))
			eligible := tx.Session(&gorm.Session{NewDB: true})
			for _, id := range ids {
				u := usage[id]
				expr.WriteString(" WHEN ? THEN ?")
				args = append(args, id, u.LastUsedAt)
				// 在写入时比较，避免覆盖扫描期间执行的恢复操作。
				eligible = eligible.Or("id = ? AND model_name = ? AND (last_used_at IS NULL OR last_used_at < ?)", id, u.ModelName, u.LastUsedAt)
			}
			expr.WriteString(" ELSE last_used_at END")
			res := tx.Model(&Model{}).Where(eligible).UpdateColumn("last_used_at", gorm.Expr(expr.String(), args...))
			if res.Error != nil {
				return res.Error
			}
			updated += int(res.RowsAffected)
		}
		return nil
	})
	return len(usage), updated, err
}
