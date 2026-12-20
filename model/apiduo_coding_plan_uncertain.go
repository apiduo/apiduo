package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrCodingUncertainConflict = errors.New("Coding Plan reservation is no longer eligible for manual settlement")

type CodingUncertainReservation struct {
	Id                int    `json:"id"`
	RequestId         string `json:"request_id"`
	UserId            int    `json:"user_id"`
	TokenId           int    `json:"token_id"`
	SeatId            int    `json:"seat_id"`
	ModelName         string `json:"model_name"`
	ReservedQuota     int64  `json:"reserved_quota"`
	ExecutionState    string `json:"execution_state"`
	SettlementPending bool   `json:"settlement_pending"`
	ReservedAt        int64  `json:"reserved_at"`
	UpdatedAt         int64  `json:"updated_at"`
	Revision          int    `json:"revision"`
}

type CodingUncertainPage struct {
	Items      []CodingUncertainReservation `json:"items"`
	NextCursor int                          `json:"next_cursor"`
}

func ListCodingPlanUncertainReservations(sid, cursor, limit int) (CodingUncertainPage, error) {
	var page CodingUncertainPage
	if sid <= 0 || cursor < 0 || limit < 1 || limit > 100 {
		return page, common.NewMessage("Invalid parameters")
	}
	err := DB.Select("id").Where("id = ? AND coding_enabled = ?", sid, true).Take(&UserSubscription{}).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return page, ErrCodingPlanSubscriptionMissing
	}
	if err != nil {
		return page, err
	}
	err = DB.Model(&CodingPlanReservation{}).Where("user_subscription_id = ? AND status = ? AND execution_state = ? AND id > ?", sid, CodingReservationStatusReserved, codingExecutionUncertain, cursor).
		Order("id").Limit(limit + 1).Find(&page.Items).Error
	if len(page.Items) > limit {
		page.NextCursor = page.Items[limit-1].Id
		page.Items = page.Items[:limit]
	}
	return page, err
}

type CodingUncertainSettlement struct {
	SubscriptionId int    `json:"subscription_id"`
	RequestId      string `json:"request_id"`
	ReservedQuota  int64  `json:"reserved_quota"`
	SettledQuota   int64  `json:"settled_quota"`
	Delta          int64  `json:"delta"`
	Revision       int    `json:"revision"`
}

func (audit CodingPlanAudit) ResolveUncertainCodingPlanReservation(sid int, requestID string, actual int64, expected int, reason, evidence string) (CodingUncertainSettlement, error) {
	var result CodingUncertainSettlement
	reason, evidence = strings.TrimSpace(reason), strings.TrimSpace(evidence)
	if sid <= 0 || strings.TrimSpace(requestID) == "" || utf8.RuneCountInString(requestID) > 128 || actual < 0 || actual > common.MaxQuota || expected < 0 ||
		reason == "" || utf8.RuneCountInString(reason) > 200 || evidence == "" || utf8.RuneCountInString(evidence) > 500 {
		return result, common.NewMessage("Invalid parameters")
	}
	var events codingGateEvents
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		err := lockForUpdate(tx).Where("id = ? AND coding_enabled = ?", sid, true).Take(&sub).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrCodingPlanSubscriptionMissing
		}
		if err != nil {
			return err
		}
		var pre SubscriptionPreConsumeRecord
		q := lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestID, sid).Limit(1).Find(&pre)
		if q.Error != nil {
			return q.Error
		}
		if pre.Id == 0 || pre.Status != "consumed" || pre.RequestId != requestID || pre.UserId != sub.UserId {
			return ErrCodingUncertainConflict
		}
		var r CodingPlanReservation
		q = lockForUpdate(tx).Where("request_id = ? AND user_subscription_id = ?", requestID, sid).Limit(1).Find(&r)
		if q.Error != nil {
			return q.Error
		}
		if r.Id == 0 || r.RequestId != requestID || r.UserId != sub.UserId || r.ReservedQuota < 0 || r.ReservedQuota != pre.PreConsumed ||
			r.Status != CodingReservationStatusReserved || r.ExecutionState != codingExecutionUncertain || r.SettlementPending || r.SettlementDelta != 0 ||
			r.SettledAt != 0 || r.SettledQuota != 0 || r.Revision != expected {
			return ErrCodingUncertainConflict
		}
		// Never lock tasks under a subscription. A legacy NULL is ambiguous until the archive worker indexes it.
		q = tx.Select("id").Where("coding_request_id = ? OR (coding_request_id IS NULL AND user_id = ?)", requestID, r.UserId).Limit(1).Find(&Task{})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected > 0 {
			return ErrCodingUncertainConflict
		}
		q = tx.Select("id").Where("request_id = ? AND event_type NOT IN ?", requestID, []string{"reserve", "reserve_adjust"}).Limit(1).Find(&CodingPlanUsageEvent{})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected > 0 {
			return ErrCodingUncertainConflict
		}
		if r.SeatId > 0 {
			if _, err := lockCodingSeat(tx, sid, r.SeatId); err != nil {
				return err
			}
		}
		delta := actual - r.ReservedQuota
		if err := settleLockedCodingReservation(tx, &sub, &r, delta, &events); err != nil {
			return err
		}
		result = CodingUncertainSettlement{SubscriptionId: sid, RequestId: requestID, ReservedQuota: r.ReservedQuota, SettledQuota: actual, Delta: delta, Revision: r.Revision}
		return audit.enqueue(tx, 0, "coding_plan.uncertain_settle", map[string]any{
			"subscription_id": sid, "request_id": requestID, "target_user_id": r.UserId, "seat_id": r.SeatId, "actual_quota": actual,
			"reserved_quota": r.ReservedQuota, "delta": delta, "expected_revision": expected, "revision": r.Revision,
			"reason_length": utf8.RuneCountInString(reason), "reason_sha256": fmt.Sprintf("%x", common.Sha256Raw([]byte(reason))),
			"evidence_length": utf8.RuneCountInString(evidence), "evidence_sha256": fmt.Sprintf("%x", common.Sha256Raw([]byte(evidence))),
		})
	})
	if err != nil {
		return CodingUncertainSettlement{}, err
	}
	events.apply()
	return result, nil
}
