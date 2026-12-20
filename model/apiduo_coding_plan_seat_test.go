package model

import (
	"errors"
	"math"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
		{Name: "X", Kind: "fake"}, {Name: " ", Kind: "project"}, {Name: strings.Repeat("字", 65), Kind: "project"}, {Name: "X", Kind: "project", Note: strings.Repeat("字", 256)},
		{Name: "X", Kind: "service", BudgetMode: "soft"}, {Name: "X", Kind: "service", BudgetMode: "soft", BudgetQuota: math.MaxInt64/4 + 1}, {Name: "X", Kind: "project", BudgetMode: "enforced"},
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
	require.Len(t, list.Seats, 1)
	assert.Equal(t, a.Id, list.Seats[0].Id)
	assert.Equal(t, 1, list.UsedSeatSlots)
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
	}{{id, 0, codingplan.CodeTeamSeatRequired, 400}, {id, 99999, codingplan.CodeTeamSeatInvalid, 403}, {other.Id, a.Id, codingplan.CodeTeamSeatInvalid, 403}} {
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
	result, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	assert.Equal(t, seat.Id, result.CodingSeatId)
	_, err = ArchiveCodingPlanSeat(sub.UserId, sub.Id, seat.Id)
	require.NoError(t, err)
	replay, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	assert.Equal(t, seat.Id, replay.CodingSeatId)
	duplicate, ok, err := preConsumeCodingPlanSubscriptionTx(req)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, seat.Id, duplicate.CodingSeatId)
	require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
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

func TestCodingPlanPersonalAdmissionSnapshot(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, nil).sub
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, 0, "personal", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "personal", 10)
	req.TokenId = token.Id
	first, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	assert.Zero(t, first.CodingSeatId)
	replay, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	assert.Zero(t, replay.CodingSeatId)
}

func TestCodingPlanTeamAdmissionRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		status     int
	}{
		{"suspend-seat", codingplan.CodeSeatDisabled, 403},
		{"archive-seat", codingplan.CodeTokenRevoked, 403},
		{"suspend-token", codingplan.CodeTokenRevoked, 403},
		{"revoke-token", codingplan.CodeTokenRevoked, 403},
		{"expire-token", codingplan.CodeTokenExpired, 403},
		{"zero-token", codingplan.CodeTokenInvalid, 401},
		{"missing-token", codingplan.CodeTokenInvalid, 401},
		{"wrong-user", codingplan.CodeTokenInvalid, 401},
		{"wrong-subscription", codingplan.CodeTokenInvalid, 401},
		{"zero-seat", codingplan.CodeSeatDisabled, 403},
		{"missing-seat", codingplan.CodeSeatDisabled, 403},
		{"foreign-seat", codingplan.CodeSeatDisabled, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
				s.CodingTeamSeats, s.CodingRPMLimit, s.AmountUsed = 2, 5, 7
			}).sub
			seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "desk", Kind: "project"})
			require.NoError(t, err)
			token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "task", 0, nil)
			require.NoError(t, err)
			_, err = GetCodingPlanSubscriptionForToken(token, GetDBTimestamp())
			require.NoError(t, err)
			require.Equal(t, CodingPlanTokenStatusActive, EffectiveCodingPlanTokenStatus(token, GetDBTimestamp()))
			require.Equal(t, CodingSeatActive, seat.Status)
			req := admissionRequest(sub, tc.name, 10)
			req.TokenId = token.Id
			switch tc.name {
			case "suspend-seat":
				_, err = SuspendCodingPlanSeat(sub.UserId, sub.Id, seat.Id)
			case "archive-seat":
				_, err = ArchiveCodingPlanSeat(sub.UserId, sub.Id, seat.Id)
			case "suspend-token":
				_, err = UpdateCodingPlanToken(sub.UserId, token.Id, CodingPlanTokenPatch{Status: common.GetPointer(CodingPlanTokenStatusSuspended)})
			case "revoke-token":
				_, err = RevokeCodingPlanToken(sub.UserId, token.Id)
			case "expire-token":
				err = DB.Model(token).Update("expires_at", GetDBTimestamp()-1).Error
			case "zero-token":
				req.TokenId = 0
			case "missing-token":
				req.TokenId++
			case "wrong-user":
				err = DB.Model(token).Update("user_id", sub.UserId+1).Error
			case "wrong-subscription":
				err = DB.Model(token).Update("user_subscription_id", sub.Id+1).Error
			case "zero-seat":
				err = DB.Model(token).Update("seat_id", 0).Error
			case "missing-seat":
				err = DB.Model(token).Update("seat_id", seat.Id+100).Error
			case "foreign-seat":
				err = DB.Model(&CodingPlanSeat{}).Where("id = ?", seat.Id).Update("user_subscription_id", sub.Id+1).Error
			}
			require.NoError(t, err)
			result, err := PreConsumeCodingPlanSubscription(req)
			assertCodingGateError(t, err, tc.code, tc.status)
			assert.Nil(t, result)
			assertCodingAdmissionRejected(t, sub)
		})
	}
}

func assertCodingAdmissionRejected(t *testing.T, sub UserSubscription) {
	t.Helper()
	var current UserSubscription
	require.NoError(t, DB.First(&current, sub.Id).Error)
	assert.Equal(t, sub.AmountUsed, current.AmountUsed)
	for _, table := range []any{&SubscriptionPreConsumeRecord{}, &CodingPlanReservation{}} {
		var count int64
		require.NoError(t, DB.Model(table).Where("user_subscription_id = ?", sub.Id).Count(&count).Error)
		assert.Zero(t, count)
	}
	gate, err := GetCodingPlanGateUsage(sub.Id, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, gate)
}

func TestCodingPlanSeatAdmissionRace(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			for _, tc := range []struct {
				name, code string
				status     int
				disable    func(int, int, int) (*CodingPlanSeatView, error)
			}{
				{"suspend", codingplan.CodeSeatDisabled, 403, SuspendCodingPlanSeat},
				{"archive", codingplan.CodeTokenRevoked, 403, ArchiveCodingPlanSeat},
				{"enable-cap", codingplan.CodeGateUnavailable, 503, func(user, sid, seat int) (*CodingPlanSeatView, error) {
					return UpdateCodingPlanSeat(user, sid, seat, CodingPlanSeatPatch{ConcurrencyLimit: common.GetPointer(1)})
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					sub := seedCodingPlanMatrixAdmission(t, db).sub
					require.NoError(t, db.Model(&sub).Updates(map[string]any{"coding_team_seats": 2, "coding_rpm_limit": 5}).Error)
					seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "desk", Kind: "project"})
					require.NoError(t, err)
					token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "task", 0, nil)
					require.NoError(t, err)
					req := admissionRequest(sub, tc.name, 8)
					req.TokenId = token.Id
					// 幂等复查已移到订阅锁后。非 SQLite 在加锁前主动建立事务快照，复现旧读竞态。
					paused, resume := make(chan struct{}), make(chan struct{})
					const hook = "coding_admission_interleave"
					if dialect == "sqlite" {
						// BEGIN IMMEDIATE 已持有写锁，在事务前的 ready 预检暂停。
						var pausedOnce sync.Once
						common.RDB.AddHook(gateCommandHook(func(cmd redis.Cmder) {
							if cmd.Name() == "exists" && cmd.Args()[1] == codingPlanGateReadyKey() {
								pausedOnce.Do(func() { close(paused); <-resume })
							}
						}))
					} else {
						callback := db.Callback().Query()
						reads := 0
						require.NoError(t, callback.Before("*").Register(hook, func(tx *gorm.DB) {
							if _, ok := tx.Statement.Dest.(*UserSubscription); !ok {
								return
							}
							if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
								return
							}
							reads++
							if reads != 1 {
								return
							}
							var version int
							if err := tx.Session(&gorm.Session{NewDB: true}).Model(&CodingPlanSeat{}).Select("version").Where("id = ?", seat.Id).Row().Scan(&version); err != nil {
								tx.AddError(err)
								return
							}
							close(paused)
							<-resume
						}))
						defer func() { assert.NoError(t, callback.Remove(hook)) }()
					}
					done := make(chan error, 1)
					go func() {
						_, err := PreConsumeCodingPlanSubscription(req)
						done <- err
					}()
					select {
					case err := <-done:
						t.Fatalf("admission ended before seat change: %v", err)
					case <-paused:
					}
					_, disableErr := tc.disable(sub.UserId, sub.Id, seat.Id)
					close(resume)
					err = <-done
					require.NoError(t, disableErr)
					assertCodingGateError(t, err, tc.code, tc.status)
					if tc.status == 503 {
						n, err := RecoverCodingPlanGateSubscriptions(1)
						require.NoError(t, err)
						require.Equal(t, 1, n)
					}
					assertCodingAdmissionRejected(t, sub)
				})
			}
			t.Run("admission-before-archive", func(t *testing.T) {
				sub := seedCodingPlanMatrixAdmission(t, db).sub
				require.NoError(t, db.Model(&sub).Update("coding_team_seats", 2).Error)
				seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "first", Kind: "project"})
				require.NoError(t, err)
				token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "task", 0, nil)
				require.NoError(t, err)
				req := admissionRequest(sub, "admit-first", 8)
				req.TokenId = token.Id
				// 预扣已持有订阅和席位锁。归档事务读到的月用量必须包含这次预扣。
				locked, resume := make(chan struct{}), make(chan struct{})
				var observed int64
				const hook = "coding_archive_interleave"
				require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
					select {
					case <-locked:
						if current, ok := tx.Statement.Dest.(*UserSubscription); ok {
							observed = current.AmountUsed
						}
					default:
						if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
							return
						}
						if _, ok := tx.Statement.Dest.(*CodingPlanSeat); ok && tx.Statement.TableExpr == nil {
							close(locked)
							<-resume
						}
					}
				}))
				defer func() { assert.NoError(t, db.Callback().Query().Remove(hook)) }()
				done := make(chan error, 1)
				go func() {
					_, err := PreConsumeCodingPlanSubscription(req)
					done <- err
				}()
				select {
				case err := <-done:
					t.Fatalf("admission ended before taking seat lock: %v", err)
				case <-locked:
				}
				close(resume)
				_, err = ArchiveCodingPlanSeat(sub.UserId, sub.Id, seat.Id)
				require.NoError(t, <-done)
				require.NoError(t, err)
				assert.Equal(t, req.Amount, observed)
				var r CodingPlanReservation
				require.NoError(t, db.Where("request_id = ?", req.RequestId).First(&r).Error)
				assert.Equal(t, seat.Id, r.SeatId)
				require.NoError(t, RefundCodingPlanSubscription(req.RequestId))
				require.NoError(t, db.First(&sub, sub.Id).Error)
				assert.Zero(t, sub.AmountUsed)
			})
		})
	}
}

func TestCodingPlanTaskAttributionFallback(t *testing.T) {
	truncateTables(t)
	sub := newCodingPlanTestSubscription(t, 702, nil)
	other := newCodingPlanTestSubscription(t, 702, nil)
	require.NoError(t, DB.Create(&User{Id: sub.UserId, Username: "task-fallback", AffCode: "taskattr", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, DB.Create(&CodingPlanReservation{RequestId: "mismatch", UserId: sub.UserId, UserSubscriptionId: other.Id, SeatId: 88, TokenId: 99}).Error)
	const failLookup = "coding_task_attribution_error"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(failLookup, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*CodingPlanReservation); ok {
			tx.AddError(errors.New("reservation lookup failed"))
		}
	}))
	failed := RecordTaskBillingLogParams{}.WithCodingPlanTask(&Task{
		UserId: sub.UserId, Group: CodingPlanLogGroup, TaskID: "failed-read",
		PrivateData: TaskPrivateData{SubscriptionId: other.Id, Execution: &TaskExecutionSnapshot{RequestID: "mismatch"}},
	})
	require.NoError(t, DB.Callback().Query().Remove(failLookup))
	assert.Equal(t, other.Id, failed.CodingSubscriptionId)
	assert.Zero(t, failed.CodingTokenId)
	assert.Zero(t, failed.CodingSeatId)
	assert.Equal(t, "mismatch", failed.CodingOriginRequestId)
	assert.Equal(t, 2, failed.CodingEventKind)
	for _, tc := range []struct {
		origin    string
		id, quota int
	}{
		{"missing", sub.Id, 8}, {"mismatch", sub.Id, 3}, {"", sub.Id, 2}, {"unknown", 0, 5},
	} {
		task := &Task{TaskID: "task-" + tc.origin, UserId: sub.UserId, Group: CodingPlanLogGroup, PrivateData: TaskPrivateData{SubscriptionId: tc.id}}
		if tc.origin != "" {
			task.PrivateData.Execution = &TaskExecutionSnapshot{RequestID: tc.origin}
		}
		p := RecordTaskBillingLogParams{UserId: sub.UserId, Group: task.Group, LogType: LogTypeRefund, Quota: tc.quota}.WithCodingPlanTask(task)
		assert.Equal(t, 2, p.CodingEventKind)
		assert.Equal(t, tc.origin, p.CodingOriginRequestId)
		assert.Equal(t, tc.id, p.CodingSubscriptionId)
		assert.Zero(t, p.CodingSeatId)
		assert.Zero(t, p.CodingTokenId)
		RecordTaskBillingLog(p)
	}
	var logs []Log
	require.NoError(t, DB.Where("user_id = ?", sub.UserId).Order("id").Find(&logs).Error)
	require.Len(t, logs, 4)
	assert.Equal(t, "unknown", logs[3].CodingOriginRequestId)
	assert.Equal(t, 2, logs[3].CodingEventKind)
	assert.Zero(t, logs[3].CodingSubscriptionId)
	for _, s := range []*UserSubscription{&sub, &other} {
		usage, err := GetCodingPlanScopedUsage(t.Context(), s, CodingPlanUsageParams{Range: "7d"})
		require.NoError(t, err)
		details, err := ListCodingPlanScopedUsageLogs(t.Context(), s, CodingPlanUsageParams{Range: "7d"}, 20, "")
		require.NoError(t, err)
		if s == &sub {
			assert.EqualValues(t, -13, usage.Summary.Consumed)
			assert.Len(t, details.Rows, 3)
		} else {
			assert.Zero(t, usage.Summary)
			assert.Empty(t, details.Rows)
		}
	}
}

func codingBudgetRequest(t *testing.T, mode string) (UserSubscription, *CodingPlanSeatView, CodingPlanAdmissionRequest) {
	t.Helper()
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats = 2
		s.AmountTotal, s.CodingWindow5hQuota, s.CodingWindowWeekQuota = 5000, 5000, 5000
	}).sub
	seat, err := CreateCodingPlanSeat(sub.UserId, sub.Id, CodingPlanSeatCreate{Name: "dev", Kind: "project", BudgetMode: mode, BudgetQuota: 1000})
	require.NoError(t, err)
	token, _, err := CreateCodingPlanToken(sub.UserId, sub.Id, seat.Id, "dev", 0, nil)
	require.NoError(t, err)
	req := admissionRequest(sub, "dev", 799)
	req.TokenId = token.Id
	return sub, seat, req
}

func TestCodingPlanSeatProjectionFailure(t *testing.T) {
	sub, _, req := codingBudgetRequest(t, "soft")
	_, err := PreConsumeCodingPlanSubscription(req)
	require.NoError(t, err)
	const hook = "unavailable_projection"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "coding_plan_seat_usage" {
			tx.AddError(errors.New("projection unavailable"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(hook)) })
	list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	assert.False(t, list.UsageAvailable)
	require.Len(t, list.Seats, 1)
	assert.False(t, list.Seats[0].UsageAvailable)
	assert.Zero(t, list.Seats[0].OccupiedQuota)
	assert.Zero(t, list.Seats[0].UsedQuota)
	assert.Zero(t, list.Seats[0].ReservedQuota)
}

func TestCodingPlanSeatListEmptyConcurrencyAvailable(t *testing.T) {
	sub := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingTeamSeats, s.CodingSeatTokenLimit, s.CodingSeatConcurrencyLimit = 2, 2, 2
	}).sub
	list, err := ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	assert.Empty(t, list.Seats)
	assert.Zero(t, list.UsedSeatSlots)
	assert.True(t, list.ConcurrencyAvailable)
	assert.True(t, list.UsageAvailable)

	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = true })
	list, err = ListCodingPlanSeats(sub.UserId, sub.Id)
	require.NoError(t, err)
	assert.False(t, list.ConcurrencyAvailable)
}
