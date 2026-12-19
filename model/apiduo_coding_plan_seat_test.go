package model

import (
	"math"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanTeamValidation(t *testing.T) {
	plan := codingPlanMatrixPlan("Team", 0)
	for _, tc := range []struct {
		seats, per, total int
		enabled, valid    bool
	}{
		{0, 0, 4, false, true}, {2, 0, 4, false, false}, {0, 1, 4, false, false},
		{-1, 0, 4, true, false}, {1, 0, 4, true, false}, {101, 0, 200, true, false},
		{100, 1000, 1000, true, true}, {2, 1001, 2000, true, false}, {2, -1, 4, true, false},
		{3, 1, 2, true, false}, {2, 4, 3, true, false}, {0, 0, 1, true, true}, {2, 0, 2, true, true},
	} {
		plan.CodingTeamSeats, plan.CodingSeatTokenLimit, plan.CodingTokenLimit, plan.CodingEnabled = tc.seats, tc.per, tc.total, tc.enabled
		assert.Equal(t, tc.valid, ValidateCodingPlanConfig(plan) == nil, "%+v", tc)
	}
}

func TestCodingPlanSeatLifecycle(t *testing.T) {
	truncateTables(t)
	const uid = 602
	personal := newCodingPlanTestSubscription(t, uid, nil)
	key, _, err := CreateCodingPlanToken(uid, personal.Id, 88, "personal", 0, nil)
	require.NoError(t, err)
	assert.Zero(t, key.SeatId)
	list, err := ListCodingPlanSeats(uid, personal.Id)
	require.NoError(t, err)
	assert.False(t, list.TeamEnabled)
	assert.NotNil(t, list.Seats)
	assert.Empty(t, list.Seats)
	create := CodingPlanSeatCreate{Name: "  Team A  ", Kind: CodingSeatKindProject, BudgetQuota: 11}
	_, err = CreateCodingPlanSeat(uid, personal.Id, create)
	assertCodingGateError(t, err, codingplan.CodeTeamNotEnabled, 403)
	team := newCodingPlanTestSubscription(t, uid, map[string]any{"coding_team_seats": 2, "coding_token_limit": 4, "coding_seat_token_limit": 2})
	id := team.Id
	_, err = CreateCodingPlanSeat(uid+1, id, create)
	require.ErrorIs(t, err, ErrCodingPlanSubscriptionMissing)
	_, err = ListCodingPlanSeats(uid+1, id)
	require.ErrorIs(t, err, ErrCodingPlanSubscriptionMissing)
	for _, req := range []CodingPlanSeatCreate{
		{Name: "X", Kind: "legacy"}, {Name: "X", Kind: "fake"}, {Name: " ", Kind: "project"}, {Name: strings.Repeat("字", 65), Kind: "project"}, {Name: "X", Kind: "project", Note: strings.Repeat("字", 256)},
		{Name: "X", Kind: "service", BudgetMode: "soft"}, {Name: "X", Kind: "service", BudgetMode: "soft", BudgetQuota: math.MaxInt64/4 + 1}, {Name: "X", Kind: "project", BudgetMode: "enforced"}, {Name: " LEGACY SHARED KEYS ", Kind: "project"},
	} {
		_, err = CreateCodingPlanSeat(uid, id, req)
		require.Error(t, err, "%+v", req)
	}
	a, err := CreateCodingPlanSeat(uid, id, create)
	require.NoError(t, err)
	assert.Equal(t, "Team A", a.Name)
	assert.Zero(t, a.BudgetQuota)
	assert.Equal(t, 1, a.Version)
	assert.Equal(t, uid, a.CreatedBy)
	create.Name = "team a"
	_, err = CreateCodingPlanSeat(uid, id, create)
	assertCodingGateError(t, err, codingplan.CodeTeamSeatNameTaken, 409)
	list, err = ListCodingPlanSeats(uid, id)
	require.NoError(t, err)
	require.Len(t, list.Seats, 2)
	assert.Equal(t, 1, list.UsedSeatSlots)
	legacy := list.LegacySeatId
	assert.Equal(t, LegacyCodingSeatName, list.Seats[1].Name)
	_, err = ArchiveCodingPlanSeat(uid, id, legacy)
	assertCodingGateError(t, err, codingplan.CodeTeamSeatInvalid, 403)
	_, err = SuspendCodingPlanSeat(uid, id, legacy)
	require.Error(t, err)
	_, err = UpdateCodingPlanSeat(uid, id, legacy, CodingPlanSeatPatch{Name: common.GetPointer("x")})
	require.Error(t, err)
	_, err = UpdateCodingPlanSeat(uid, id, legacy, CodingPlanSeatPatch{Note: common.GetPointer("ok")})
	require.NoError(t, err)
	_, err = UpdateCodingPlanSeat(uid, id, a.Id, CodingPlanSeatPatch{BudgetMode: common.GetPointer("soft")})
	assertCodingGateError(t, err, codingplan.CodeTeamSeatBudgetInvalid, 400)
	patched, err := UpdateCodingPlanSeat(uid, id, a.Id, CodingPlanSeatPatch{BudgetMode: common.GetPointer("soft"), BudgetQuota: common.GetPointer(int64(22)), ExpectedVersion: 1})
	require.NoError(t, err)
	assert.EqualValues(t, 22, patched.BudgetQuota)
	_, err = UpdateCodingPlanSeat(uid, id, a.Id, CodingPlanSeatPatch{ExpectedVersion: 1, Note: common.GetPointer("stale")})
	assertCodingGateError(t, err, codingplan.CodeTeamVersionConflict, 409)
	patched, err = UpdateCodingPlanSeat(uid, id, a.Id, CodingPlanSeatPatch{BudgetMode: common.GetPointer("shared")})
	require.NoError(t, err)
	assert.Zero(t, patched.BudgetQuota)
	b, err := CreateCodingPlanSeat(uid, id, CodingPlanSeatCreate{Name: "B", Kind: "service"})
	require.NoError(t, err)
	_, err = UpdateCodingPlanSeat(uid, id, b.Id, CodingPlanSeatPatch{Name: common.GetPointer(" team A ")})
	assertCodingGateError(t, err, codingplan.CodeTeamSeatNameTaken, 409)
	other := newCodingPlanTestSubscription(t, uid, map[string]any{"coding_team_seats": 2})
	for _, tc := range []struct {
		sub, seat int
		code      string
		status    int
	}{{id, 0, codingplan.CodeTeamSeatRequired, 400}, {id, legacy, codingplan.CodeTeamSeatInvalid, 403}, {id, 99999, codingplan.CodeTeamSeatInvalid, 403}, {other.Id, a.Id, codingplan.CodeTeamSeatInvalid, 403}} {
		_, _, err = CreateCodingPlanToken(uid, tc.sub, tc.seat, "test", 0, nil)
		assertCodingGateError(t, err, tc.code, tc.status)
	}
	first, _, err := CreateCodingPlanToken(uid, id, a.Id, "first", 0, nil)
	require.NoError(t, err)
	_, err = UpdateCodingPlanToken(uid, first.Id, CodingPlanTokenPatch{Status: common.GetPointer(CodingPlanTokenStatusSuspended)})
	require.NoError(t, err)
	second, _, err := CreateCodingPlanToken(uid, id, a.Id, "second", 0, nil)
	require.NoError(t, err)
	_, _, err = CreateCodingPlanToken(uid, id, a.Id, "third", 0, nil)
	assertCodingGateError(t, err, codingplan.CodeTeamSeatTokenLimitReached, 409)
	require.NoError(t, DB.Model(second).Update("last_used_at", 123).Error)
	suspended, err := SuspendCodingPlanSeat(uid, id, a.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 2, suspended.TokenCount)
	assert.EqualValues(t, 1, suspended.ActiveTokenCount)
	assert.EqualValues(t, 123, suspended.LastUsedAt)
	again, err := SuspendCodingPlanSeat(uid, id, a.Id)
	require.NoError(t, err)
	assert.Equal(t, suspended.Version, again.Version)
	_, _, err = CreateCodingPlanToken(uid, id, a.Id, "third", 0, nil)
	assertCodingGateError(t, err, codingplan.CodeTeamSeatNotActive, 403)
	_, err = CreateCodingPlanSeat(uid, id, CodingPlanSeatCreate{Name: "C", Kind: "project"})
	assertCodingGateError(t, err, codingplan.CodeTeamSeatLimitReached, 409)
	resumed, err := ResumeCodingPlanSeat(uid, id, a.Id)
	require.NoError(t, err)
	assert.Equal(t, CodingSeatActive, resumed.Status)
	_, err = ArchiveCodingPlanSeat(uid+1, id, a.Id)
	require.ErrorIs(t, err, ErrCodingPlanSubscriptionMissing)
	archived, err := ArchiveCodingPlanSeat(uid, id, a.Id)
	require.NoError(t, err)
	assert.Zero(t, archived.TokenCount)
	assert.Positive(t, archived.ArchivedAt)
	again, err = ArchiveCodingPlanSeat(uid, id, a.Id)
	require.NoError(t, err)
	assert.Equal(t, archived, again)
	_, err = ResumeCodingPlanSeat(uid, id, a.Id)
	assertCodingGateError(t, err, codingplan.CodeTeamSeatArchived, 403)
	_, err = UpdateCodingPlanToken(uid, first.Id, CodingPlanTokenPatch{Status: common.GetPointer(CodingPlanTokenStatusActive)})
	require.ErrorContains(t, err, "revoked")
	keys, err := ListCodingPlanTokensByUser(uid)
	require.NoError(t, err)
	require.Len(t, keys, 3)
	for i, k := range keys[:2] {
		assert.Equal(t, "Team A", k.SeatName)
		assert.Equal(t, CodingPlanTokenStatusRevoked, k.Status)
		assert.Equal(t, archived.ArchivedAt, k.RevokedAt)
		assert.Equal(t, 2+i, k.Version)
	}
	_, err = CreateCodingPlanSeat(uid, id, create)
	require.NoError(t, err)
}

func TestCodingPlanSeatConcurrentLimits(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := newCodingPlanTestSubscription(t, 608, map[string]any{"coding_team_seats": 2, "coding_seat_token_limit": 1})
			personal := newCodingPlanTestSubscription(t, 609, nil)
			old, _, err := CreateCodingPlanToken(609, personal.Id, 0, "existing", 0, nil)
			require.NoError(t, err)
			change, err := EnableCodingPlanTeamTx(personal.Id, 3, 2, 5)
			require.NoError(t, err)
			assert.EqualValues(t, 1, change.BoundTokens)
			require.NoError(t, db.First(&personal, personal.Id).Error)
			assert.Equal(t, 3, personal.CodingTeamSeats)
			assert.Equal(t, 2, personal.CodingSeatTokenLimit)
			assert.Equal(t, 5, personal.CodingTokenLimit)
			require.NoError(t, db.First(old, old.Id).Error)
			assert.Equal(t, change.LegacySeatId, old.SeatId)
			var wg sync.WaitGroup
			var errs [2]error
			for i := range errs {
				wg.Go(func() {
					_, errs[i] = CreateCodingPlanSeat(608, sub.Id, CodingPlanSeatCreate{Name: []string{"Desk", " desk "}[i], Kind: "personal"})
				})
			}
			wg.Wait()
			if errs[0] != nil {
				errs[0], errs[1] = errs[1], errs[0]
			}
			require.NoError(t, errs[0])
			assertCodingGateError(t, errs[1], codingplan.CodeTeamSeatNameTaken, 409)
			var seat CodingPlanSeat
			require.NoError(t, db.Where("user_subscription_id = ?", sub.Id).First(&seat).Error)
			for i := range errs {
				wg.Go(func() { _, _, errs[i] = CreateCodingPlanToken(608, sub.Id, seat.Id, "desk", 0, nil) })
			}
			wg.Wait()
			if errs[0] != nil {
				errs[0], errs[1] = errs[1], errs[0]
			}
			require.NoError(t, errs[0])
			assertCodingGateError(t, errs[1], codingplan.CodeTeamSeatTokenLimitReached, 409)
			archived, err := ArchiveCodingPlanSeat(608, sub.Id, seat.Id)
			require.NoError(t, err)
			assert.Zero(t, archived.TokenCount)
			var issued CodingPlanToken
			require.NoError(t, db.Where("seat_id = ?", seat.Id).First(&issued).Error)
			assert.Equal(t, CodingPlanTokenStatusRevoked, issued.Status)
		})
	}
}

func TestCodingPlanSeatLogAttribution(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) { s.CodingTeamSeats = 2 })
	sub := fx.sub
	require.NoError(t, DB.Create(&User{Id: sub.UserId, Username: "seat-attribution", AffCode: "seatattr", Status: common.UserStatusEnabled}).Error)
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "A", Kind: "service"})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "task", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "seat-orig", 20)
	req.TokenId = token.Id
	_, err = PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	var r CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", req.RequestId).First(&r).Error)
	assert.Equal(t, seat.Id, r.SeatId)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	c.Set(common.RequestIdKey, req.RequestId)
	c.Set(CodingPlanSubscriptionContextKey, &sub)
	c.Set(CodingPlanSeatContextKey, seat.Id)
	c.Set(CodingPlanTokenContextKey, token.Id)
	RecordConsumeLog(c, sub.UserId, RecordConsumeLogParams{Group: CodingPlanLogGroup, ModelName: "m", Quota: 20})
	task := &Task{Group: CodingPlanLogGroup, UserId: sub.UserId, PrivateData: TaskPrivateData{SubscriptionId: sub.Id, Execution: &TaskExecutionSnapshot{RequestID: req.RequestId}}}
	for _, typ := range []int{LogTypeConsume, LogTypeRefund} {
		RecordTaskBillingLog(RecordTaskBillingLogParams{UserId: sub.UserId, Group: task.Group, LogType: typ, Quota: 2}.WithCodingPlanTask(task))
	}
	var logs []Log
	require.NoError(t, DB.Where("user_id = ?", sub.UserId).Order("id").Find(&logs).Error)
	require.Len(t, logs, 3)
	for i, row := range logs {
		assert.Equal(t, []int{1, 2, 2}[i], row.CodingEventKind)
		assert.Equal(t, seat.Id, row.CodingSeatId)
		assert.Equal(t, sub.Id, row.CodingSubscriptionId)
		assert.Equal(t, token.Id, row.CodingTokenId)
		assert.Zero(t, row.TokenId)
		assert.Equal(t, req.RequestId, row.CodingOriginRequestId)
	}
}
