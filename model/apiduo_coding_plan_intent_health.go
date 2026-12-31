package model

import (
	"strconv"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// codingHealthyIntentAge bounds how old an unconfirmed positive-settlement intent
// may be while still treated as normal in-flight pipeline work at the moment the
// admission wait budget expires. It is strictly below codingAdmissionIntentBudget
// (3.5s) so genuinely stuck intents age past this window inside one budget window.
const codingHealthyIntentAge = 2 * time.Second

// codingGateIntentFailClosed counts fail-closed 503 rejections caused by stuck
// positive-settlement intents. It is counted separately from (and excluded from)
// codingGateUnavailable so financial fail-closed protection is distinguishable
// from Redis/database infrastructure unavailability in node health logs.
var codingGateIntentFailClosed atomic.Uint64

// TakeCodingPlanIntentFailClosedCounter returns and resets the number of
// financial fail-closed 503 rejections caused by stuck positive-settlement intents.
func TakeCodingPlanIntentFailClosedCounter() uint64 {
	return codingGateIntentFailClosed.Swap(0)
}

func codingIntentClockExpr() any {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		return gorm.Expr("EXTRACT(EPOCH FROM NOW())::bigint")
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		return gorm.Expr("CAST(strftime('%s','now') AS INTEGER)")
	default:
		return gorm.Expr("UNIX_TIMESTAMP()")
	}
}

// hasStuckCodingPlanIntentNow runs a single point-in-time read (invoked ONLY when
// the positive-intent wait budget has already expired — zero cost on normal
// admissions) to determine whether currently unconfirmed positive intents are
// genuinely stuck versus freshly published healthy pipeline work.
//
// Fail-closed rules:
//   - Any task billing_settle_pending with billing_pending_target > quota is stuck
//     (its lifecycle spans upstream task execution and is never a sub-second
//     transaction pipeline).
//   - Any positive-settlement reservation intent whose original publish time
//     (intent_at, falling back to updated_at for legacy rows) is older than
//     codingHealthyIntentAge is stuck.
//   - Legacy rows with intent_at IS NULL and unsettled pending state conservatively
//     fall back to updated_at; they age out on the same 2s threshold.
//   - If the check itself cannot read DB, caller treats it as stuck (503).
func hasStuckCodingPlanIntentNow(sid int) (bool, error) {
	if DB == nil {
		return true, nil
	}
	clockSQL := ""
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		clockSQL = "(EXTRACT(EPOCH FROM NOW())::bigint - " + strconv.FormatInt(int64(codingHealthyIntentAge/time.Second), 10) + ")"
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		clockSQL = "(CAST(strftime('%s','now') AS INTEGER) - " + strconv.FormatInt(int64(codingHealthyIntentAge/time.Second), 10) + ")"
	default:
		clockSQL = "(UNIX_TIMESTAMP() - " + strconv.FormatInt(int64(codingHealthyIntentAge/time.Second), 10) + ")"
	}
	var stuck int64
	q := DB.Model(&CodingPlanReservation{}).
		Where("user_subscription_id = ? AND settlement_pending = ? AND settled_at = 0", sid, true).
		Where("((status = ? AND settlement_delta > 0) OR (status = ? AND settlement_delta > -reserved_quota))",
			CodingReservationStatusReserved, CodingReservationStatusRefunded).
		// intent_at = 0 (rows written before this version while still pending) is
		// conservatively treated as stuck: never fall back to updated_at which gets
		// refreshed by background retry touches and could mask a stuck intent.
		Where("(COALESCE(intent_at, 0) = 0 OR intent_at < " + clockSQL + ")").
		Limit(1).Count(&stuck)
	if q.Error != nil {
		return false, q.Error
	}
	if stuck > 0 {
		return true, nil
	}
	var taskPending int64
	tq := DB.Model(&Task{}).
		Where("billing_pending_subscription_id = ? AND billing_settle_pending = ? AND billing_pending_target > quota", sid, true).
		Limit(1).Count(&taskPending)
	if tq.Error != nil {
		return false, tq.Error
	}
	return taskPending > 0, nil
}
