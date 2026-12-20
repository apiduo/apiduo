package model

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"

	"gorm.io/gorm"
)

type CodingPlanLedgerSeatReport struct {
	SeatId             int    `json:"seat_id"`
	SeatName           string `json:"seat_name"`
	EventCount         int64  `json:"event_count"`
	EventReserved      int64  `json:"event_reserved"`
	EventSettled       int64  `json:"event_settled"`
	EventTotal         int64  `json:"event_total"`
	ProjectionReserved int64  `json:"projection_reserved"`
	ProjectionSettled  int64  `json:"projection_settled"`
	Ok                 bool   `json:"ok"`
}

type CodingPlanLedgerReport struct {
	CheckScope               string                       `json:"check_scope"`
	SubscriptionId           int                          `json:"subscription_id"`
	CodingEnabled            bool                         `json:"coding_enabled"`
	AmountTotal              int64                        `json:"amount_total"`
	AmountUsed               int64                        `json:"amount_used"`
	EventCount               int64                        `json:"event_count"`
	LastEventAt              int64                        `json:"last_event_at"`
	EventReserved            int64                        `json:"event_reserved"`
	EventSettled             int64                        `json:"event_settled"`
	EventTotal               int64                        `json:"event_total"`
	EventBalance             int64                        `json:"event_balance"`
	ReservedReservations     int64                        `json:"reserved_reservations"`
	ReservedReservationQuota int64                        `json:"reserved_reservation_quota"`
	SettledReservations      int64                        `json:"settled_reservations"`
	SettledReservationQuota  int64                        `json:"settled_reservation_quota"`
	Seats                    []CodingPlanLedgerSeatReport `json:"seats"`
	Ok                       bool                         `json:"ok"`
	Issues                   []string                     `json:"issues"`
}

func ListCodingPlanLedgerAuditIDs(afterID, limit int) ([]int, error) {
	if limit <= 0 {
		limit = 50
	}
	var ids []int
	err := DB.Model(&UserSubscription{}).Where("coding_enabled = ? AND id > ?", true, afterID).Order("id").Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

func BuildCodingPlanLedgerReport(subscriptionId int) (CodingPlanLedgerReport, error) {
	return BuildCodingPlanLedgerReportContext(context.Background(), subscriptionId)
}

func BuildCodingPlanLedgerReportContext(ctx context.Context, subscriptionId int) (CodingPlanLedgerReport, error) {
	report := CodingPlanLedgerReport{CheckScope: "ledger_and_projection", SubscriptionId: subscriptionId, Seats: []CodingPlanLedgerSeatReport{}, Issues: []string{}}
	// A single snapshot keeps concurrent settlements from producing false mismatches.
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := tx.Select("id", "coding_enabled", "amount_total", "amount_used").Where("id = ?", subscriptionId).First(&sub).Error; err != nil {
			return err
		}
		report.CodingEnabled, report.AmountTotal, report.AmountUsed = sub.CodingEnabled, sub.AmountTotal, sub.AmountUsed
		var sums, archived []CodingPlanLedgerBaseline
		if err := tx.Where("user_subscription_id = ?", subscriptionId).Find(&archived).Error; err != nil {
			return err
		}
		if err := tx.Model(&CodingPlanUsageEvent{}).Select(`seat_id, COUNT(*) AS event_count, MAX(posted_at) AS last_event_at,
			SUM(reserved_delta) AS event_reserved, SUM(settled_delta) AS event_settled, SUM(total_delta) AS event_total`).
			Where("user_subscription_id = ?", subscriptionId).Group("seat_id").Scan(&sums).Error; err != nil {
			return err
		}
		bySeat := make(map[int]CodingPlanLedgerSeatReport, len(sums))
		for _, sum := range append(sums, archived...) {
			report.SettledReservations += sum.SettledReservations
			report.SettledReservationQuota += sum.SettledReservationQuota
			if sum.EventCount == 0 {
				continue
			}
			row := bySeat[sum.SeatId]
			row.SeatId = sum.SeatId
			row.EventCount += sum.EventCount
			row.EventReserved += sum.EventReserved
			row.EventSettled += sum.EventSettled
			row.EventTotal += sum.EventTotal
			bySeat[sum.SeatId] = row
			report.EventCount += sum.EventCount
			report.LastEventAt = max(report.LastEventAt, sum.LastEventAt)
			report.EventReserved += sum.EventReserved
			report.EventSettled += sum.EventSettled
			report.EventTotal += sum.EventTotal
		}
		report.EventBalance = report.EventReserved + report.EventSettled + report.EventTotal
		if report.EventBalance != report.AmountUsed {
			report.Issues = append(report.Issues, fmt.Sprintf("subscription %d: expected %d from events, amount_used is %d", subscriptionId, report.EventBalance, report.AmountUsed))
		}
		var projections []CodingPlanSeatUsage
		if err := tx.Where("user_subscription_id = ?", subscriptionId).Find(&projections).Error; err != nil {
			return err
		}
		usage := make(map[int]CodingPlanSeatUsage, len(projections))
		for _, u := range projections {
			usage[u.SeatId] = u
			if _, ok := bySeat[u.SeatId]; !ok {
				bySeat[u.SeatId] = CodingPlanLedgerSeatReport{SeatId: u.SeatId}
			}
		}
		var seats []CodingPlanSeat
		if err := tx.Select("id", "name").Where("user_subscription_id = ?", subscriptionId).Find(&seats).Error; err != nil {
			return err
		}
		for _, s := range seats {
			if row, ok := bySeat[s.Id]; ok {
				row.SeatName = s.Name
				bySeat[s.Id] = row
			}
		}
		for _, id := range slices.Sorted(maps.Keys(bySeat)) {
			row := bySeat[id]
			u, exists := usage[id]
			row.ProjectionReserved, row.ProjectionSettled = u.ReservedQuota, u.SettledQuota
			switch {
			case row.EventCount == 0 || id == 0 && exists:
				report.Issues = append(report.Issues, fmt.Sprintf("seat %d: expected no projection, found reserved %d settled %d", id, u.ReservedQuota, u.SettledQuota))
			case id > 0 && !exists:
				report.Issues = append(report.Issues, fmt.Sprintf("seat %d: expected reserved %d settled %d, projection missing", id, row.EventReserved, row.EventSettled))
			case id > 0 && (row.EventReserved != u.ReservedQuota || row.EventSettled != u.SettledQuota):
				report.Issues = append(report.Issues, fmt.Sprintf("seat %d: expected reserved %d settled %d, projection reserved %d settled %d", id, row.EventReserved, row.EventSettled, u.ReservedQuota, u.SettledQuota))
			default:
				row.Ok = true
			}
			report.Seats = append(report.Seats, row)
		}
		var totals []struct {
			Status          string
			Requests, Quota int64
		}
		if err := tx.Model(&CodingPlanReservation{}).
			Select("status, COUNT(*) AS requests, SUM(CASE WHEN status = ? THEN reserved_quota ELSE settled_quota END) AS quota", CodingReservationStatusReserved).
			Where("user_subscription_id = ? AND status IN ?", subscriptionId, []string{CodingReservationStatusReserved, CodingReservationStatusSettled}).
			Group("status").Scan(&totals).Error; err != nil {
			return err
		}
		for _, r := range totals {
			if r.Status == CodingReservationStatusReserved {
				report.ReservedReservations, report.ReservedReservationQuota = r.Requests, r.Quota
			} else {
				report.SettledReservations += r.Requests
				report.SettledReservationQuota += r.Quota
			}
		}
		report.Ok = len(report.Issues) == 0
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return report, err
}
