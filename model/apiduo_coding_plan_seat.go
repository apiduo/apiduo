package model

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const (
	CodingSeatKindLegacy     = "legacy"
	CodingSeatKindPersonal   = "personal"
	CodingSeatKindProject    = "project"
	CodingSeatKindService    = "service"
	CodingSeatActive         = "active"
	CodingSeatSuspended      = "suspended"
	CodingSeatArchived       = "archived"
	CodingSeatBudgetShared   = "shared"
	CodingSeatBudgetSoft     = "soft"
	CodingSeatBudgetEnforced = "enforced"
	LegacyCodingSeatName     = "Legacy shared keys"
)

type CodingPlanSeat struct {
	Id                 int    `json:"id" gorm:"primaryKey"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index;not null"`
	Name               string `json:"name" gorm:"type:varchar(64);not null"`
	Kind               string `json:"kind" gorm:"type:varchar(16);not null"`
	Status             string `json:"status" gorm:"type:varchar(16);not null"`
	BudgetMode         string `json:"budget_mode" gorm:"type:varchar(16);not null"`
	ConcurrencyLimit   int    `json:"concurrency_limit" gorm:"type:int;not null;default:0"`
	BudgetQuota        int64  `json:"budget_quota" gorm:"type:bigint;not null;default:0"`
	Note               string `json:"note" gorm:"type:varchar(255);not null;default:''"`
	Version            int    `json:"version" gorm:"type:int;not null;default:1"`
	CreatedBy          int    `json:"-"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
	ArchivedAt         int64  `json:"archived_at" gorm:"type:bigint;not null;default:0"`
}

type CodingPlanSeatView struct {
	EffectiveConcurrencyLimit int  `json:"effective_concurrency_limit"`
	ActiveConcurrency         int  `json:"active_concurrency"`
	ConcurrencyAvailable      bool `json:"concurrency_available"`
	UsageAvailable            bool `json:"usage_available"`
	CodingPlanSeat
	TokenCount       int64 `json:"token_count"`
	ActiveTokenCount int64 `json:"active_token_count"`
	UsedQuota        int64 `json:"used_quota"`
	ReservedQuota    int64 `json:"reserved_quota"`
	LastUsedAt       int64 `json:"last_used_at"`
}

type CodingPlanSeatList struct {
	ConcurrencyAvailable       bool                 `json:"concurrency_available"`
	UsageAvailable             bool                 `json:"usage_available"`
	SubscriptionId             int                  `json:"subscription_id"`
	PlanTitle                  string               `json:"plan_title"`
	TeamEnabled                bool                 `json:"team_enabled"`
	CodingTeamSeats            int                  `json:"coding_team_seats"`
	CodingSeatTokenLimit       int                  `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int                  `json:"coding_seat_concurrency_limit"`
	CodingTokenLimit           int                  `json:"coding_token_limit"`
	UsedSeatSlots              int                  `json:"used_seat_slots"`
	LegacySeatId               int                  `json:"legacy_seat_id"`
	Seats                      []CodingPlanSeatView `json:"seats"`
}

type CodingPlanSeatCreate struct {
	ConcurrencyLimit int    `json:"concurrency_limit"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	Note             string `json:"note"`
	BudgetMode       string `json:"budget_mode"`
	BudgetQuota      int64  `json:"budget_quota"`
}

type CodingPlanSeatPatch struct {
	ConcurrencyLimit *int    `json:"concurrency_limit"`
	Name             *string `json:"name"`
	Note             *string `json:"note"`
	BudgetMode       *string `json:"budget_mode"`
	BudgetQuota      *int64  `json:"budget_quota"`
	ExpectedVersion  int     `json:"expected_version"`
}

var (
	errInvalidCodingSeat  = newCodingPlanGateError(codingplan.CodeTeamSeatInvalid, "Invalid Coding Plan seat")
	errInvalidSeatRequest = newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, "Invalid Coding Plan seat request")
	errSeatArchived       = newCodingPlanGateError(codingplan.CodeTeamSeatArchived, "Coding Plan seat has been archived")
	errTeamDisabled       = newCodingPlanGateError(codingplan.CodeTeamNotEnabled, "Coding Plan team is not enabled")
)

func GetOwnedCodingPlanSubscription(db *gorm.DB, userID, subID int) (*UserSubscription, error) {
	if userID <= 0 || subID <= 0 {
		return nil, ErrCodingPlanSubscriptionMissing
	}
	var sub UserSubscription
	err := db.Where("id = ? AND user_id = ? AND coding_enabled = ?", subID, userID, true).First(&sub).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCodingPlanSubscriptionMissing
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

func codingPlanTitle(planID int) string {
	var plan SubscriptionPlan
	if planID > 0 {
		DB.Select("title").Where("id = ?", planID).Limit(1).Find(&plan)
	}
	return plan.Title
}

// 调用方先锁订阅，避免并发创建多个历史分组。
func EnsureLegacyCodingSeatTx(tx *gorm.DB, sub *UserSubscription) (*CodingPlanSeat, error) {
	if sub == nil || sub.Id <= 0 || sub.CodingTeamSeats <= 0 {
		return nil, errTeamDisabled
	}
	var seat CodingPlanSeat
	result := lockForUpdate(tx).Where("user_subscription_id = ? AND kind = ?", sub.Id, CodingSeatKindLegacy).Limit(1).Find(&seat)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		seat = CodingPlanSeat{
			UserSubscriptionId: sub.Id, Name: LegacyCodingSeatName, Kind: CodingSeatKindLegacy,
			Status: CodingSeatActive, BudgetMode: CodingSeatBudgetShared, Version: 1, CreatedBy: sub.UserId,
		}
		if err := tx.Create(&seat).Error; err != nil {
			return nil, err
		}
	}
	return &seat, nil
}

func lockCodingSeat(tx *gorm.DB, subID, seatID int) (*CodingPlanSeat, error) {
	var seat CodingPlanSeat
	err := lockForUpdate(tx).Where("id = ? AND user_subscription_id = ?", seatID, subID).First(&seat).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errInvalidCodingSeat
	}
	if err != nil {
		return nil, err
	}
	return &seat, nil
}

func (seat *CodingPlanSeat) effectiveConcurrencyLimit(sub *UserSubscription) int {
	if seat.Kind == CodingSeatKindLegacy {
		return 0
	}
	if seat.ConcurrencyLimit > 0 {
		return seat.ConcurrencyLimit
	}
	return max(0, sub.CodingSeatConcurrencyLimit)
}

func (seat *CodingPlanSeat) normalize(tx *gorm.DB, checkName bool, concurrency int) error {
	if err := codingplan.ValidateSeatConcurrencyLimit(seat.ConcurrencyLimit, concurrency); err != nil {
		return newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, err.Error())
	}
	seat.Name = strings.TrimSpace(seat.Name)
	seat.Note = strings.TrimSpace(seat.Note)
	if seat.Name == "" || utf8.RuneCountInString(seat.Name) > 64 || utf8.RuneCountInString(seat.Note) > 255 || strings.ContainsRune(seat.Name+seat.Note, 0) {
		return errInvalidSeatRequest
	}
	switch seat.BudgetMode {
	case CodingSeatBudgetShared:
		seat.BudgetQuota = 0
	case CodingSeatBudgetSoft, CodingSeatBudgetEnforced:
		if seat.BudgetQuota <= 0 || seat.BudgetQuota > math.MaxInt64/4 {
			return newCodingPlanGateError(codingplan.CodeTeamSeatBudgetInvalid, "Invalid Coding Plan seat budget")
		}
	default:
		return newCodingPlanGateError(codingplan.CodeTeamSeatBudgetInvalid, "Invalid Coding Plan seat budget mode")
	}
	if !checkName {
		return nil
	}
	// 三库的 LOWER 和排序规则不同，统一按 Go 的 Unicode 小写比较，含预留的历史分组名。
	var names []string
	if err := tx.Model(&CodingPlanSeat{}).Where("user_subscription_id = ? AND status <> ? AND id <> ?", seat.UserSubscriptionId, CodingSeatArchived, seat.Id).Pluck("name", &names).Error; err != nil {
		return err
	}
	key := strings.ToLower(seat.Name)
	for _, name := range append(names, LegacyCodingSeatName) {
		if strings.ToLower(strings.TrimSpace(name)) == key {
			return newCodingPlanGateError(codingplan.CodeTeamSeatNameTaken, "Coding Plan seat name is already taken")
		}
	}
	return nil
}

func ListCodingPlanSeats(userID, subID int) (CodingPlanSeatList, error) {
	var sub *UserSubscription
	var seats []CodingPlanSeat
	var list CodingPlanSeatList
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		sub, err = GetOwnedCodingPlanSubscription(lockForUpdate(tx), userID, subID)
		if err != nil || sub.CodingTeamSeats == 0 {
			return err
		}
		legacy, err := EnsureLegacyCodingSeatTx(tx, sub)
		if err != nil {
			return err
		}
		list.LegacySeatId = legacy.Id
		return tx.Where("user_subscription_id = ?", subID).Order("id asc").Find(&seats).Error
	})
	if err != nil {
		return list, err
	}
	list.SubscriptionId = sub.Id
	list.PlanTitle = codingPlanTitle(sub.PlanId)
	list.TeamEnabled = sub.CodingTeamSeats > 0
	list.CodingTeamSeats = sub.CodingTeamSeats
	list.CodingSeatTokenLimit = sub.CodingSeatTokenLimit
	list.CodingSeatConcurrencyLimit = sub.CodingSeatConcurrencyLimit
	list.CodingTokenLimit = sub.CodingTokenLimit
	list.Seats = make([]CodingPlanSeatView, len(seats))
	for i, seat := range seats {
		list.Seats[i].CodingPlanSeat = seat
		if seat.Kind != CodingSeatKindLegacy && (seat.Status == CodingSeatActive || seat.Status == CodingSeatSuspended) {
			list.UsedSeatSlots++
		}
	}
	list.UsageAvailable = true
	if len(seats) > 0 {
		err = populateCodingSeatUsage(sub, list.Seats)
		list.UsageAvailable = list.Seats[0].UsageAvailable
		list.ConcurrencyAvailable = list.Seats[0].ConcurrencyAvailable
	}
	return list, err
}

func populateCodingSeatConcurrency(sub *UserSubscription, views []CodingPlanSeatView) {
	for i := range views {
		views[i].EffectiveConcurrencyLimit = views[i].effectiveConcurrencyLimit(sub)
	}
	if codingPlanGateRedisReady() != nil {
		return
	}
	ctx := context.Background()
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	counts := make([]*redis.IntCmd, len(views))
	minScore := strconv.FormatInt(time.Now().UnixMilli()+1, 10)
	for i := range views {
		if views[i].Kind != CodingSeatKindLegacy {
			counts[i] = pipe.ZCount(ctx, codingPlanSeatConcurrencyKey(sub.Id, views[i].Id), minScore, "+inf")
		}
	}
	if pipe.Len() == 0 {
		pipe.Ping(ctx)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return
	}
	for i, count := range counts {
		views[i].ConcurrencyAvailable = true
		if count != nil {
			views[i].ActiveConcurrency = int(count.Val())
		}
	}
}

func populateCodingSeatUsage(sub *UserSubscription, views []CodingPlanSeatView) error {
	populateCodingSeatConcurrency(sub, views)
	var counts []struct {
		SeatId                                   int
		TokenCount, ActiveTokenCount, LastUsedAt int64
	}
	query := DB.Model(&CodingPlanToken{}).Where("user_subscription_id = ?", sub.Id)
	if len(views) == 1 {
		query = query.Where("seat_id = ?", views[0].Id)
	}
	err := query.Select("seat_id, SUM(CASE WHEN status IN (?, ?) THEN 1 ELSE 0 END) AS token_count, SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS active_token_count, MAX(last_used_at) AS last_used_at", CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended, CodingPlanTokenStatusActive).Group("seat_id").Scan(&counts).Error
	if err != nil {
		return err
	}
	used, err := ListCodingPlanSeatCycleUsage(context.Background(), sub)
	if err != nil {
		common.SysLog(common.LogText("failed to read Coding Plan seat usage for subscription %d: %s", sub.Id, err.Error()))
	}
	byID := make(map[int]*CodingPlanSeatView, len(views))
	for i := range views {
		v := &views[i]
		byID[v.Id] = v
		v.UsageAvailable = err == nil
		v.UsedQuota = used[v.Id]
	}
	for _, c := range counts {
		if v := byID[c.SeatId]; v != nil {
			v.TokenCount, v.ActiveTokenCount, v.LastUsedAt = c.TokenCount, c.ActiveTokenCount, c.LastUsedAt
		}
	}
	return nil
}

func CreateCodingPlanSeat(userID, subID int, req CodingPlanSeatCreate) (*CodingPlanSeatView, error) {
	return CodingPlanAudit(nil).CreateSeat(userID, subID, req)
}

func (audit CodingPlanAudit) CreateSeat(userID, subID int, req CodingPlanSeatCreate) (*CodingPlanSeatView, error) {
	var sub *UserSubscription
	seat := CodingPlanSeat{
		UserSubscriptionId: subID, Name: req.Name, Kind: req.Kind, Note: req.Note,
		ConcurrencyLimit: req.ConcurrencyLimit, BudgetMode: req.BudgetMode, BudgetQuota: req.BudgetQuota,
		Status: CodingSeatActive, Version: 1, CreatedBy: userID,
	}
	if seat.BudgetMode == "" {
		seat.BudgetMode = CodingSeatBudgetShared
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		sub, err = GetOwnedCodingPlanSubscription(lockForUpdate(tx), userID, subID)
		if err != nil {
			return err
		}
		if sub.CodingTeamSeats == 0 {
			return errTeamDisabled
		}
		switch seat.Kind {
		case CodingSeatKindPersonal, CodingSeatKindProject, CodingSeatKindService:
		default:
			return newCodingPlanGateError(codingplan.CodeTeamSeatKindInvalid, "Invalid Coding Plan seat kind")
		}
		if err := seat.normalize(tx, true, sub.CodingConcurrencyLimit); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&CodingPlanSeat{}).Where("user_subscription_id = ? AND kind <> ? AND status IN ?", subID, CodingSeatKindLegacy, []string{CodingSeatActive, CodingSeatSuspended}).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(sub.CodingTeamSeats) {
			return newCodingPlanGateError(codingplan.CodeTeamSeatLimitReached, "Coding Plan seat limit reached")
		}
		if err := tx.Create(&seat).Error; err != nil {
			return err
		}
		return audit.enqueue(tx, userID, "coding_plan.seat_create", map[string]any{"user_subscription_id": subID, "seat_id": seat.Id, "after": seat})
	})
	if err != nil {
		return nil, err
	}
	views := []CodingPlanSeatView{{CodingPlanSeat: seat}}
	if err := populateCodingSeatUsage(sub, views); err != nil {
		common.SysLog(common.LogText("failed to read Coding Plan seat counts for subscription %d: %s", subID, err.Error()))
	}
	return &views[0], nil
}

func UpdateCodingPlanSeat(userID, subID, seatID int, patch CodingPlanSeatPatch) (*CodingPlanSeatView, error) {
	return CodingPlanAudit(nil).ChangeSeat(userID, subID, seatID, "", &patch)
}

func SuspendCodingPlanSeat(userID, subID, seatID int) (*CodingPlanSeatView, error) {
	return CodingPlanAudit(nil).ChangeSeat(userID, subID, seatID, CodingSeatSuspended, nil)
}

func ResumeCodingPlanSeat(userID, subID, seatID int) (*CodingPlanSeatView, error) {
	return CodingPlanAudit(nil).ChangeSeat(userID, subID, seatID, CodingSeatActive, nil)
}

func ArchiveCodingPlanSeat(userID, subID, seatID int) (*CodingPlanSeatView, error) {
	return CodingPlanAudit(nil).ChangeSeat(userID, subID, seatID, CodingSeatArchived, nil)
}

func (audit CodingPlanAudit) ChangeSeat(userID, subID, seatID int, status string, patch *CodingPlanSeatPatch) (*CodingPlanSeatView, error) {
	var sub *UserSubscription
	var seat *CodingPlanSeat
	action := "coding_plan.seat_update"
	if patch == nil {
		switch status {
		case CodingSeatSuspended:
			action = "coding_plan.seat_suspend"
		case CodingSeatActive:
			action = "coding_plan.seat_resume"
		case CodingSeatArchived:
			action = "coding_plan.seat_archive"
		default:
			return nil, errInvalidSeatRequest
		}
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		sub, err = GetOwnedCodingPlanSubscription(lockForUpdate(tx), userID, subID)
		if err != nil {
			return err
		}
		if sub.CodingTeamSeats == 0 {
			return errTeamDisabled
		}
		seat, err = lockCodingSeat(tx, subID, seatID)
		if err != nil {
			return err
		}
		if seat.Kind == CodingSeatKindLegacy && (patch == nil || patch.Name != nil || patch.BudgetMode != nil || patch.BudgetQuota != nil || patch.ConcurrencyLimit != nil) {
			return errInvalidCodingSeat
		}
		if patch == nil && seat.Status == status {
			return nil
		}
		if seat.Status == CodingSeatArchived {
			return errSeatArchived
		}
		before := *seat
		var revoked int64
		now := common.GetTimestamp()
		if patch != nil {
			if patch.Name == nil && patch.Note == nil && patch.BudgetMode == nil && patch.BudgetQuota == nil && patch.ConcurrencyLimit == nil {
				return errInvalidSeatRequest
			}
			if patch.ExpectedVersion > 0 && patch.ExpectedVersion != seat.Version {
				return newCodingPlanGateError(codingplan.CodeTeamVersionConflict, "Coding Plan seat version conflict")
			}
			if patch.Name != nil {
				seat.Name = *patch.Name
			}
			if patch.Note != nil {
				seat.Note = *patch.Note
			}
			if patch.BudgetMode != nil {
				seat.BudgetMode = *patch.BudgetMode
			}
			if patch.ConcurrencyLimit != nil {
				seat.ConcurrencyLimit = *patch.ConcurrencyLimit
			}
			if patch.BudgetQuota != nil {
				seat.BudgetQuota = *patch.BudgetQuota
			}
			if err := seat.normalize(tx, patch.Name != nil, sub.CodingConcurrencyLimit); err != nil {
				return err
			}
		} else {
			seat.Status = status
			if status == CodingSeatArchived {
				seat.ArchivedAt = now
				result := tx.Model(&CodingPlanToken{}).
					Where("user_subscription_id = ? AND seat_id = ? AND status IN ?", subID, seatID, []string{CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended}).
					Updates(map[string]any{
						"status": CodingPlanTokenStatusRevoked, "revoked_at": now,
						"updated_at": now, "version": gorm.Expr("version + 1"),
					})
				if result.Error != nil {
					return result.Error
				}
				revoked = result.RowsAffected
			}
		}
		seat.Version++
		seat.UpdatedAt = now
		if err := tx.Save(seat).Error; err != nil {
			return err
		}
		return audit.enqueue(tx, userID, action, map[string]any{"user_subscription_id": subID, "seat_id": seatID, "before": before, "after": *seat, "revoked_tokens": revoked})
	})
	if err != nil {
		return nil, err
	}
	views := []CodingPlanSeatView{{CodingPlanSeat: *seat}}
	if err := populateCodingSeatUsage(sub, views); err != nil {
		common.SysLog(common.LogText("failed to read Coding Plan seat counts for subscription %d: %s", subID, err.Error()))
	}
	return &views[0], nil
}

type CodingPlanTeamChange struct {
	UserSubscriptionId         int              `json:"user_subscription_id"`
	CodingTeamSeats            int              `json:"coding_team_seats"`
	CodingSeatTokenLimit       int              `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int              `json:"coding_seat_concurrency_limit"`
	CodingTokenLimit           int              `json:"coding_token_limit"`
	LegacySeatId               int              `json:"legacy_seat_id"`
	BoundTokens                int64            `json:"bound_tokens"`
	Before                     UserSubscription `json:"-"`
}

func EnableCodingPlanTeamTx(subID, seats, seatLimit, tokenLimit, seatConcurrencyLimit int) (CodingPlanTeamChange, error) {
	return CodingPlanAudit(nil).EnableCodingPlanTeamTx(subID, seats, seatLimit, tokenLimit, seatConcurrencyLimit)
}

func (audit CodingPlanAudit) EnableCodingPlanTeamTx(subID, seats, seatLimit, tokenLimit, seatConcurrencyLimit int) (CodingPlanTeamChange, error) {
	var result CodingPlanTeamChange
	err := DB.Transaction(func(tx *gorm.DB) error {
		sub := &result.Before
		err := lockForUpdate(tx).Where("id = ? AND coding_enabled = ?", subID, true).First(sub).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrCodingPlanSubscriptionMissing
		}
		if err != nil {
			return err
		}
		if sub.CodingTeamSeats != 0 {
			return newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, "Coding Plan team is already enabled")
		}
		if seats < 2 {
			return newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, "Coding Plan team seats must be between 2 and 100")
		}
		if tokenLimit < 0 || tokenLimit > math.MaxInt32 || (tokenLimit > 0 && tokenLimit <= sub.CodingTokenLimit) {
			return newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, "Coding Plan token limit must be zero or higher than the current limit")
		}
		if tokenLimit == 0 {
			tokenLimit = sub.CodingTokenLimit
		}
		if err := codingplan.ValidateTeamLimits(true, seats, seatLimit, tokenLimit, seatConcurrencyLimit, sub.CodingConcurrencyLimit); err != nil {
			return newCodingPlanGateError(codingplan.CodeTeamSeatInvalidRequest, err.Error())
		}
		next := *sub
		next.CodingTeamSeats, next.CodingSeatTokenLimit, next.CodingTokenLimit = seats, seatLimit, tokenLimit
		next.CodingSeatConcurrencyLimit = seatConcurrencyLimit
		if err := tx.Model(&next).Select("coding_team_seats", "coding_seat_token_limit", "coding_seat_concurrency_limit", "coding_token_limit", "updated_at").Updates(&next).Error; err != nil {
			return err
		}
		legacy, err := EnsureLegacyCodingSeatTx(tx, &next)
		if err != nil {
			return err
		}
		bound := tx.Model(&CodingPlanToken{}).Where("user_subscription_id = ? AND seat_id = 0", subID).Updates(map[string]any{"seat_id": legacy.Id, "version": gorm.Expr("version + 1"), "updated_at": common.GetTimestamp()})
		if bound.Error != nil {
			return bound.Error
		}
		result.UserSubscriptionId, result.CodingTeamSeats, result.CodingSeatTokenLimit, result.CodingTokenLimit = subID, seats, seatLimit, tokenLimit
		result.CodingSeatConcurrencyLimit = seatConcurrencyLimit
		result.LegacySeatId, result.BoundTokens = legacy.Id, bound.RowsAffected
		return audit.enqueue(tx, 0, "coding_plan.team_enable", map[string]any{
			"target_user_id":       sub.UserId,
			"user_subscription_id": subID,
			"plan_id":              sub.PlanId,
			"legacy_seat_id":       result.LegacySeatId,
			"bound_tokens":         result.BoundTokens,
			"changed": map[string]any{
				"coding_team_seats":             map[string]any{"before": sub.CodingTeamSeats, "after": result.CodingTeamSeats},
				"coding_seat_token_limit":       map[string]any{"before": sub.CodingSeatTokenLimit, "after": result.CodingSeatTokenLimit},
				"coding_seat_concurrency_limit": map[string]any{"before": sub.CodingSeatConcurrencyLimit, "after": result.CodingSeatConcurrencyLimit},
				"coding_token_limit":            map[string]any{"before": sub.CodingTokenLimit, "after": result.CodingTokenLimit},
			},
		})
	})
	return result, err
}

const (
	codingTeamDeleteBlocked = "Team subscriptions cannot be deleted; cancel the subscription instead"
	codingTeamResetBlocked  = "Team subscription usage cannot be reset"
)

func guardCodingTeamSubscription(tx *gorm.DB, sub *UserSubscription, message string) error {
	if sub.CodingTeamSeats > 0 {
		return common.NewMessage(message)
	}
	var seat CodingPlanSeat
	if err := lockForUpdate(tx).Select("id").Where("user_subscription_id = ?", sub.Id).Limit(1).Find(&seat).Error; err != nil {
		return err
	}
	if seat.Id != 0 {
		return common.NewMessage(message)
	}
	return nil
}
