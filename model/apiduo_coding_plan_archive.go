package model

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A seat can be deleted, or absent (seat 0). Neither case changes its historical identity.
type CodingPlanLedgerBaseline struct {
	UserSubscriptionId      int `gorm:"primaryKey;autoIncrement:false"`
	SeatId                  int `gorm:"primaryKey;autoIncrement:false"`
	EventCount              int64
	EventReserved           int64
	EventSettled            int64
	EventTotal              int64
	LastEventAt             int64
	SettledReservations     int64
	SettledReservationQuota int64
}

const codingArchivePage = 500

// NULL means an old writer hasn't indexed the immutable execution snapshot yet.
func (t *Task) BeforeCreate(_ *gorm.DB) error {
	id := t.codingRequestID()
	t.CodingRequestId = &id
	t.BillingPendingSubscriptionId = t.pendingSubscription(t.BillingPendingTarget)
	return nil
}

func (t *Task) codingRequestID() string {
	if t.PrivateData.SubscriptionId <= 0 && t.Group != CodingPlanLogGroup {
		return ""
	}
	return taskCodingPlanRequestID(t)
}

func indexCodingTaskRequests(db *gorm.DB) (int, error) {
	var tasks []Task
	if err := db.Select("id", "group", "private_data").Where("coding_request_id IS NULL").Limit(codingArchivePage).Find(&tasks).Error; err != nil {
		return 0, err
	}
	if len(tasks) == 0 {
		return 0, nil
	}
	var expr strings.Builder
	expr.WriteString("CASE id")
	args := make([]any, 0, len(tasks)*2)
	ids := make([]int64, len(tasks))
	for i := range tasks {
		ids[i] = tasks[i].ID
		expr.WriteString(" WHEN ? THEN ?")
		args = append(args, tasks[i].ID, tasks[i].codingRequestID())
	}
	expr.WriteString(" END")
	// Bypass the create-only field permission for this conditional legacy backfill.
	result := db.Table(db.NamingStrategy.TableName("Task")).Where("id IN ? AND coding_request_id IS NULL", ids).UpdateColumn("coding_request_id", gorm.Expr(expr.String(), args...))
	return len(tasks), result.Error
}

type codingArchivePageCursor struct {
	reservations, events retentionCursor
}

// The master owns one scanner. Every subscription gets one bounded page per pass.
// A restart loses only scan positions, never committed balances.
type CodingPlanArchiveScan struct {
	after int
	pages map[int]codingArchivePageCursor
}

func (s *CodingPlanArchiveScan) Run(ctx context.Context, budget time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	db := DB.WithContext(ctx)
	end, _ := ctx.Deadline()
	if s.pages == nil {
		s.pages = make(map[int]codingArchivePageCursor)
	}
	for i := range 32 {
		n, err := indexCodingTaskRequests(db)
		if err != nil {
			return 0, err
		}
		if n == 0 {
			break
		}
		if i == 31 || !time.Now().Before(end) {
			return 0, nil
		}
	}
	var option Option
	if err := db.Where(commonKeyCol+" = ?", InviteReferralOptionKey).Limit(1).Find(&option).Error; err != nil {
		return 0, err
	}
	activation := DefaultInviteReferralConfig().ActivationWindowDays
	if option.Value != "" {
		var config InviteReferralConfig
		if err := common.UnmarshalJsonStr(option.Value, &config); err != nil {
			return 0, err
		}
		if config.ActivationWindowDays > 3650 || config.ActivationWindowDays < 0 {
			return 0, errors.New("invalid invitation activation window")
		}
		activation = max(activation, config.ActivationWindowDays)
	}
	total := 0
	for range 128 {
		var subs []UserSubscription
		if err := db.Select("id", "coding_window_short_seconds", "coding_window_long_seconds").
			Where("coding_enabled = ? AND id > ?", true, s.after).Order("id").Limit(64).Find(&subs).Error; err != nil {
			return total, err
		}
		for i := range subs {
			sub := &subs[i]
			s.after = sub.Id
			cursor := s.pages[sub.Id]
			n, err := cursor.archive(db, sub, activation, common.GetTimestamp())
			if err != nil {
				return total, err
			}
			if cursor == (codingArchivePageCursor{}) {
				delete(s.pages, sub.Id)
			} else {
				s.pages[sub.Id] = cursor
			}
			total += n
			if !time.Now().Before(end) {
				return total, nil
			}
		}
		if len(subs) < 64 {
			s.after = 0
			if len(s.pages) == 0 {
				break
			}
		}
	}
	return total, nil
}

func codingArchiveCutoff(sub *UserSubscription, activation, now int64) int64 {
	_, long := sub.CodingWindowSeconds()
	return now - max(30*86400, long+86400, (activation+1)*86400)
}

func (c *codingArchivePageCursor) archive(db *gorm.DB, sub *UserSubscription, activation, now int64) (int, error) {
	sid := sub.Id
	cutoff := codingArchiveCutoff(sub, activation, now)
	// Scan immutable events and reservation references before taking any hot row lock.
	var refs []CodingPlanReservation
	rq := db.Where("user_subscription_id = ? AND reserved_at > 0 AND reserved_at < ?", sid, cutoff)
	if err := c.reservations.page(rq, "reserved_at", codingArchivePage).Select("id", "request_id", "reserved_at").Find(&refs).Error; err != nil {
		return 0, err
	}
	var events []CodingPlanUsageEvent
	eq := db.Where("user_subscription_id = ? AND posted_at > 0 AND posted_at < ?", sid, cutoff)
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		eq = eq.Table(db.NamingStrategy.TableName("CodingPlanUsageEvent") + " FORCE INDEX (idx_cpue_sub_time)")
	}
	if err := c.events.page(eq, "posted_at", 2*codingArchivePage).Select("id", "request_id", "task_id", "seat_id", "reserved_delta", "settled_delta", "total_delta", "posted_at", "occurred_at").Find(&events).Error; err != nil {
		return 0, err
	}
	var next codingArchivePageCursor
	if len(refs) == codingArchivePage {
		last := refs[len(refs)-1]
		next.reservations = retentionCursor{last.ReservedAt, int64(last.Id)}
	}
	if len(events) == 2*codingArchivePage {
		last := events[len(events)-1]
		next.events = retentionCursor{last.PostedAt, last.Id}
	}
	if len(refs)+len(events) == 0 {
		*c = next
		return 0, nil
	}
	requests := make(map[string]bool, len(refs))
	for _, r := range refs {
		requests[r.RequestId] = true
	}
	for _, e := range events {
		if e.RequestId != "" {
			requests[e.RequestId] = true
		}
	}
	ids := slices.Sorted(maps.Keys(requests))
	var taskIDs []int64
	if len(ids) > 0 {
		if err := db.Model(&Task{}).Where("coding_request_id IN ?", ids).Limit(3*codingArchivePage+1).Pluck("id", &taskIDs).Error; err != nil {
			return 0, err
		}
		if len(taskIDs) > 3*codingArchivePage {
			return 0, errors.New("too many Coding Plan tasks for archive page")
		}
	}
	removed := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		// Match SettleQuota/RefundFunding lock order. New submissions require a
		// reserved row and set settlement_pending in the same transaction.
		if len(taskIDs) > 0 {
			var tasks []Task
			if err := lockForUpdate(tx).Select("id", "coding_request_id", "status", "updated_at", "finish_time", "billing_settle_pending", "private_data").
				Where("id IN ?", taskIDs).Order("id").Find(&tasks).Error; err != nil {
				return err
			}
			for _, t := range tasks {
				if t.CodingRequestId == nil {
					return errors.New("missing Coding Plan task request index")
				}
				if t.Status != TaskStatusSuccess && (t.Status != TaskStatusFailure || !t.PrivateData.FundingRefunded) ||
					t.BillingSettlePending || t.PrivateData.RefundPending || max(t.UpdatedAt, t.FinishTime) >= cutoff {
					delete(requests, *t.CodingRequestId)
				}
			}
		}
		var current UserSubscription
		if err := lockForUpdate(tx).First(&current, sid).Error; err != nil {
			return err
		}
		if current.CodingResetPending || current.CodingGateRecovery || !current.CodingEnabled || codingArchiveCutoff(&current, activation, now) < cutoff {
			return nil
		}
		// A delayed grant can re-read its entire interval using a changed configuration.
		var reward ApiduoInviteReward
		q := tx.Select("id").Where("source_subscription_id = ? AND kind = ? AND status = ?", sid, "grant", "pending").Limit(1).Find(&reward)
		if q.Error != nil || q.RowsAffected > 0 {
			return q.Error
		}
		var check CodingPlanGateCheck
		if err := tx.Select("final_state").Where("user_subscription_id = ?", sid).Limit(1).Find(&check).Error; err != nil {
			return err
		}
		if check.FinalState != "" {
			var f codingGateFinal
			if err := common.UnmarshalJsonStr(check.FinalState, &f); err != nil {
				return err
			}
			// An interrupted final pass still subtracts minutes that rolled out.
			cutoff = min(cutoff, f.Start[1]*60)
		}
		eligible, err := archiveReadyReservations(tx, &current, ids, requests, cutoff)
		if err != nil {
			return err
		}
		n, err := archiveCodingEvents(tx, sid, events, eligible, cutoff)
		if err != nil {
			return err
		}
		m, err := archiveCodingReservations(tx, sid, refs, eligible)
		removed = n + m
		return err
	})
	if err != nil {
		return 0, err
	}
	*c = next
	return removed, nil
}

func archiveReadyReservations(tx *gorm.DB, current *UserSubscription, ids []string, requests map[string]bool, cutoff int64) (map[string]int, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var protected []string
	if err := tx.Model(&SubscriptionPreConsumeRecord{}).Where("request_id IN ?", ids).Pluck("request_id", &protected).Error; err != nil {
		return nil, err
	}
	for _, id := range protected {
		delete(requests, id)
	}
	if err := tx.Model(&CodingPlanGateCompensation{}).Distinct().Where("user_subscription_id = ? AND (resolved_at = 0 OR window_rev > ?) AND request_id IN ?", current.Id, current.CodingWindowRev, ids).Pluck("request_id", &protected).Error; err != nil {
		return nil, err
	}
	for _, id := range protected {
		delete(requests, id)
	}
	var rows []CodingPlanReservation
	if err := lockForUpdate(tx).Select("id", "request_id", "user_subscription_id", "status", "reserved_at", "updated_at", "settled_at", "settlement_pending", "execution_state").
		Where("request_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	eligible := make(map[string]int, len(rows))
	for _, r := range rows {
		if r.UserSubscriptionId != current.Id || !requests[r.RequestId] || r.SettlementPending || r.ExecutionState == codingExecutionUncertain {
			continue
		}
		if r.ReservedAt <= 0 || max(r.ReservedAt, r.UpdatedAt, r.SettledAt) >= cutoff {
			continue
		}
		if r.Status == CodingReservationStatusSettled || r.Status == CodingReservationStatusRefunded {
			eligible[r.RequestId] = r.Id
		}
	}
	return eligible, nil
}

func archiveCodingEvents(tx *gorm.DB, sid int, events []CodingPlanUsageEvent, eligible map[string]int, cutoff int64) (int, error) {
	deltas := make(map[int]CodingPlanLedgerBaseline)
	var eventIDs []int64
	for _, e := range events {
		// Legacy task settlement without a reservation counts prior task events
		// to allocate revisions. Preserve those events and orphan request keys.
		if _, ok := eligible[e.RequestId]; !ok && (e.RequestId != "" || e.TaskId != "") {
			continue
		}
		if max(e.PostedAt, e.OccurredAt) >= cutoff {
			continue
		}
		b := deltas[e.SeatId]
		b.EventCount++
		b.LastEventAt = max(b.LastEventAt, e.PostedAt)
		if err := b.add(e.ReservedDelta, e.SettledDelta, e.TotalDelta, 0); err != nil {
			return 0, err
		}
		deltas[e.SeatId] = b
		eventIDs = append(eventIDs, e.Id)
	}
	if err := saveCodingBaselines(tx, sid, deltas); err != nil {
		return 0, err
	}
	if len(eventIDs) > 0 {
		result := tx.Where("user_subscription_id = ? AND id IN ?", sid, eventIDs).Delete(&CodingPlanUsageEvent{})
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected != int64(len(eventIDs)) {
			return 0, errors.New("Coding Plan event archive changed")
		}
	}
	return len(eventIDs), nil
}

func archiveCodingReservations(tx *gorm.DB, sid int, refs []CodingPlanReservation, eligible map[string]int) (int, error) {
	// Keep the unique request key until its last event has left the live ledger.
	var candidates []int
	for _, r := range refs {
		if eligible[r.RequestId] == r.Id {
			candidates = append(candidates, r.Id)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	remaining := tx.Model(&CodingPlanUsageEvent{}).Select("1").Where("request_id = " + tx.NamingStrategy.TableName("CodingPlanReservation") + ".request_id").Limit(1)
	var final []CodingPlanReservation
	if err := tx.Select("id", "seat_id", "status", "settled_quota").Where("id IN ? AND (?) IS NULL", candidates, remaining).Find(&final).Error; err != nil {
		return 0, err
	}
	if len(final) == 0 {
		return 0, nil
	}
	deltas := make(map[int]CodingPlanLedgerBaseline)
	var reservationIDs []int
	for _, r := range final {
		if r.Status == CodingReservationStatusSettled {
			b := deltas[r.SeatId]
			b.SettledReservations++
			if err := b.add(0, 0, 0, r.SettledQuota); err != nil {
				return 0, err
			}
			deltas[r.SeatId] = b
		}
		reservationIDs = append(reservationIDs, r.Id)
	}
	if err := saveCodingBaselines(tx, sid, deltas); err != nil {
		return 0, err
	}
	result := tx.Where("id IN ?", reservationIDs).Delete(&CodingPlanReservation{})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != int64(len(reservationIDs)) {
		return 0, errors.New("Coding Plan reservation archive changed")
	}
	return len(reservationIDs), nil
}

func (b *CodingPlanLedgerBaseline) add(reserved, settled, total, quota int64) error {
	fields := [...]*int64{&b.EventReserved, &b.EventSettled, &b.EventTotal, &b.SettledReservationQuota}
	for i, d := range [...]int64{reserved, settled, total, quota} {
		p := fields[i]
		if d > 0 && *p > math.MaxInt64-d || d < 0 && *p < math.MinInt64-d {
			return errors.New("Coding Plan ledger baseline overflow")
		}
		*p += d
	}
	return nil
}

func saveCodingBaselines(tx *gorm.DB, sid int, deltas map[int]CodingPlanLedgerBaseline) error {
	if len(deltas) == 0 {
		return nil
	}
	var existing []CodingPlanLedgerBaseline
	if err := tx.Where("user_subscription_id = ? AND seat_id IN ?", sid, slices.Sorted(maps.Keys(deltas))).Find(&existing).Error; err != nil {
		return err
	}
	for _, prior := range existing {
		b, ok := deltas[prior.SeatId]
		if !ok {
			continue
		}
		if err := b.add(prior.EventReserved, prior.EventSettled, prior.EventTotal, prior.SettledReservationQuota); err != nil {
			return err
		}
		b.LastEventAt = max(b.LastEventAt, prior.LastEventAt)
		b.EventCount += prior.EventCount
		b.SettledReservations += prior.SettledReservations
		deltas[prior.SeatId] = b
	}
	rows := make([]CodingPlanLedgerBaseline, 0, len(deltas))
	for seat, b := range deltas {
		b.UserSubscriptionId, b.SeatId = sid, seat
		rows = append(rows, b)
	}
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&rows).Error
}
