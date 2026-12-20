package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type LegacyCompensationReport struct {
	Total, Subscriptions, Oldest, Newest int64
	Kinds                                map[string]int64
	NullKind                             int64
	SubscriptionSample                   []int
}

// A single ordered snapshot keeps the counts consistent while recovery is running.
func InspectCodingPlanGateLegacyCompensations(ctx context.Context) (LegacyCompensationReport, error) {
	var report LegacyCompensationReport
	if DB == nil {
		return report, errors.New("database is not initialized")
	}
	db := DB.WithContext(ctx)
	table := db.NamingStrategy.TableName("CodingPlanGateCompensation")
	var count int64
	catalog := db.Table("information_schema.tables")
	switch common.MainDatabaseType() {
	case common.DatabaseTypeSQLite:
		catalog = db.Table("sqlite_master").Where("type = 'table' AND name = ?", table)
	case common.DatabaseTypeMySQL:
		catalog = catalog.Where("table_schema = DATABASE() AND table_name = ?", table)
	default:
		catalog = catalog.Where("table_schema = current_schema() AND table_name = ?", table)
	}
	if err := catalog.Count(&count).Error; err != nil || count == 0 {
		return report, err
	}
	// The read-only preflight also runs against the unmodified v2 table.
	metadata, err := db.Table(table).Limit(0).Rows()
	if err != nil {
		return report, err
	}
	columns, err := metadata.Columns()
	closeErr := metadata.Close()
	if err != nil || closeErr != nil {
		return report, errors.Join(err, closeErr)
	}
	query := legacyCodingGateEvents(db)
	for _, field := range []string{"window_rev", "window_bucket", "short_millis", "long_millis", "window_generation", "window_sum"} {
		if !slices.Contains(columns, field) {
			query = db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0 AND ("+codingGateBlockingKind()+")", codingGateNonWindowKinds)
			break
		}
	}
	col := codingGateKindColumn()
	rows, err := query.
		Select("user_subscription_id, " + col + ", COUNT(*), COALESCE(MIN(created_at), 0), COALESCE(MAX(created_at), 0)").
		Group("user_subscription_id, " + col).Order("user_subscription_id").Rows()
	if err != nil {
		return report, err
	}
	defer rows.Close()
	report.Kinds = make(map[string]int64)
	var previous sql.NullInt64
	for rows.Next() {
		var sid sql.NullInt64
		var kind sql.NullString
		var count, oldest, newest int64
		if err := rows.Scan(&sid, &kind, &count, &oldest, &newest); err != nil {
			return report, err
		}
		if sid.Valid && sid != previous {
			report.Subscriptions++
			if len(report.SubscriptionSample) < 20 {
				report.SubscriptionSample = append(report.SubscriptionSample, int(sid.Int64))
			}
		}
		previous = sid
		if kind.Valid {
			report.Kinds[kind.String] += count
		} else {
			report.NullKind += count
		}
		if report.Total == 0 || oldest < report.Oldest {
			report.Oldest = oldest
		}
		report.Newest = max(report.Newest, newest)
		report.Total += count
	}
	return report, rows.Err()
}

// Two full 366-day rebuild peaks (202864608 bytes each), rounded up to 400 MiB.
const CodingPlanRedisMinMemory = 400 << 20

type CodingPlanRedisCapacity struct {
	Used, RSS, Peak, Max uint64
	Policy               string
}

func (s CodingPlanRedisCapacity) Level() string {
	if s.Max == 0 {
		return ""
	}
	ratio := float64(s.Used) / float64(s.Max)
	switch {
	case ratio >= .8:
		return "CRITICAL"
	case ratio >= .6 || s.Max < CodingPlanRedisMinMemory:
		return "WARN"
	}
	return ""
}

func parseCodingPlanRedisMemory(info string) (CodingPlanRedisCapacity, error) {
	var s CodingPlanRedisCapacity
	fields := map[string]*uint64{"used_memory": &s.Used, "used_memory_rss": &s.RSS, "used_memory_peak": &s.Peak, "maxmemory": &s.Max}
	for line := range strings.SplitSeq(info, "\n") {
		key, raw, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		if key == "maxmemory_policy" {
			s.Policy = strings.TrimSpace(raw)
		}
		if dest, ok := fields[key]; ok {
			value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
			if err != nil {
				return s, fmt.Errorf("invalid Redis INFO field %s", key)
			}
			*dest = value
			delete(fields, key)
		}
	}
	if len(fields) != 0 || s.Policy == "" {
		return s, errors.New("incomplete Redis INFO memory")
	}
	return s, nil
}

func CheckCodingPlanRedisCapacity(ctx context.Context) (CodingPlanRedisCapacity, error) {
	if common.RDB == nil {
		return CodingPlanRedisCapacity{}, errors.New("Redis unavailable")
	}
	info, err := common.RDB.Info(ctx, "memory").Result()
	if err != nil {
		return CodingPlanRedisCapacity{}, err
	}
	return parseCodingPlanRedisMemory(info)
}
