package model

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// codingHealthyIntentAgeMs bounds how old an unconfirmed positive-settlement intent
// may be (in epoch milliseconds, computed with statement clock, never transaction
// start time) while still treated as normal in-flight pipeline work at the moment
// the admission wait budget expires. Strictly below codingAdmissionIntentBudget (3.5s).
const codingHealthyIntentAgeMs int64 = 2000

// codingGateIntentFailClosed counts fail-closed 503 rejections where a genuinely
// stuck positive-settlement intent was confirmed present at budget expiry. It is
// counted separately from (and excluded from) codingGateUnavailable so financial
// fail-closed protection is distinguishable from Redis/DB unavailability.
var codingGateIntentFailClosed atomic.Uint64

// TakeCodingPlanIntentFailClosedCounter returns and resets the number of
// financial fail-closed 503 rejections caused by stuck positive-settlement intents.
func TakeCodingPlanIntentFailClosedCounter() uint64 {
	return codingGateIntentFailClosed.Swap(0)
}

// codingIntentClockExpr yields epoch milliseconds on the DB server using
// statement/current time (PG clock_timestamp(), NOT now() which is frozen at
// transaction start) so lock-wait time never skews intent age.
func codingIntentClockExpr() any {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		return gorm.Expr("CAST(FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000) AS BIGINT)")
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		return gorm.Expr("(CAST(strftime('%s','now') AS INTEGER) * 1000 + CAST(substr(strftime('%f','now'), 4, 3) AS INTEGER))")
	default:
		return gorm.Expr("CAST(FLOOR(UNIX_TIMESTAMP(NOW(3)) * 1000) AS SIGNED)")
	}
}

func codingIntentNowMsSQLExpr() string {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		return "CAST(FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000) AS BIGINT)"
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		return "(CAST(strftime('%s','now') AS INTEGER) * 1000 + CAST(substr(strftime('%f','now'), 4, 3) AS INTEGER))"
	default:
		return "CAST(FLOOR(UNIX_TIMESTAMP(NOW(3)) * 1000) AS SIGNED)"
	}
}

// dryRunSubquery compiles a GORM subquery without executing it, returning SQL and bound vars.
func dryRunSubquery(build func(*gorm.DB) *gorm.DB, dest any) (string, []any) {
	base := build(DB.Session(&gorm.Session{DryRun: true}))
	stmt := base.Limit(1).Select("1").Find(dest).Statement
	return stmt.SQL.String(), stmt.Vars
}

// readCodingPlanIntentStateSnapshot returns a single-snapshot (stuck, young) pair
// via ONE table-less scalar SELECT and an independent 1500ms query timeout.
//
// It is ONLY invoked after the admission positive-intent wait budget has expired
// (zero extra queries on normal admission or during budget polling).
func readCodingPlanIntentStateSnapshot(sid int) (stuck bool, young bool, err error) {
	if DB == nil {
		return false, false, fmt.Errorf("database not initialized")
	}
	cutoffExpr := "(" + codingIntentNowMsSQLExpr() + " - " + fmt.Sprint(codingHealthyIntentAgeMs) + ")"

	tsql, tvars := dryRunSubquery(func(d *gorm.DB) *gorm.DB {
		return d.Model(&Task{}).
			Where("billing_pending_subscription_id = ? AND billing_settle_pending = ? AND billing_pending_target > quota", sid, true)
	}, &Task{})
	ssql, svars := dryRunSubquery(func(d *gorm.DB) *gorm.DB {
		return d.Model(&CodingPlanReservation{}).
			Where("user_subscription_id = ? AND settlement_pending = ? AND settled_at = 0", sid, true).
			Where("((status = ? AND settlement_delta > 0) OR (status = ? AND settlement_delta > -reserved_quota))",
				CodingReservationStatusReserved, CodingReservationStatusRefunded).
			Where("(COALESCE(intent_at_ms, 0) <= " + cutoffExpr + ")")
	}, &CodingPlanReservation{})
	ysql, yvars := dryRunSubquery(func(d *gorm.DB) *gorm.DB {
		return d.Model(&CodingPlanReservation{}).
			Where("user_subscription_id = ? AND settlement_pending = ? AND settled_at = 0", sid, true).
			Where("((status = ? AND settlement_delta > 0) OR (status = ? AND settlement_delta > -reserved_quota))",
				CodingReservationStatusReserved, CodingReservationStatusRefunded)
	}, &CodingPlanReservation{})

	vars := make([]any, 0, len(tvars)+len(svars)+len(yvars))
	vars = append(vars, tvars...)
	vars = append(vars, svars...)
	vars = append(vars, yvars...)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	var row struct {
		StuckTask int64 `gorm:"column:stuck_task"`
		StuckRes  int64 `gorm:"column:stuck_res"`
		HasYoung  int64 `gorm:"column:has_young"`
	}
	query := fmt.Sprintf("SELECT (EXISTS (%s)) AS stuck_task, (EXISTS (%s)) AS stuck_res, (EXISTS (%s)) AS has_young", tsql, ssql, ysql)
	q := DB.WithContext(ctx).Raw(query, vars...).Scan(&row)
	if q.Error != nil {
		return false, false, q.Error
	}
	return row.StuckTask > 0 || row.StuckRes > 0, row.HasYoung > 0, nil
}
