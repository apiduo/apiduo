package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPhoneLogLookupDB(t *testing.T) {
	t.Helper()
	prevDB := DB
	require.NoError(t, DB.AutoMigrate(&UserIdentity{}, &Log{}))

	// Reset cached table existence for new DB handle:
	userIdentTableCache.Lock()
	userIdentTableCache.db = nil
	userIdentTableCache.checkedAt = time.Time{}
	userIdentTableCache.Unlock()

	t.Setenv("APIDUO_PHONE_PEPPER", "phone-log-lookup-test-pepper-32-bytes!!")
	t.Cleanup(func() {
		DB = prevDB
		userIdentTableCache.Lock()
		userIdentTableCache.db = nil
		userIdentTableCache.checkedAt = time.Time{}
		userIdentTableCache.Unlock()
	})
}

func TestFindUserIDsByPhoneAndTailAndLogEnrichment(t *testing.T) {
	setupPhoneLogLookupDB(t)

	u1 := &User{Username: "uMobile001", DisplayName: "User A", Status: 1, AffCode: "PHLK_AFF01"}
	u2 := &User{Username: "uMobile002", DisplayName: "User B", Status: 1, AffCode: "PHLK_AFF02"}
	u3 := &User{Username: "uMobile003", DisplayName: "User C", Status: 1, AffCode: "PHLK_AFF03"}
	require.NoError(t, DB.Create([]*User{u1, u2, u3}).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		if _, err := PutUserIdentityWithTx(tx, u1.Id, AuthIdentityProviderMobile, "", "+8613888881234", ""); err != nil {
			return err
		}
		if _, err := PutUserIdentityWithTx(tx, u2.Id, AuthIdentityProviderMobile, "", "+8613999991234", ""); err != nil {
			return err
		}
		return nil
	}))

	// 1) Exact full phone -> single exact user_id (u1), never substring collision with u2 ending in 1234!
	ids, err := FindUserIDsByKeyword("13888881234", 200)
	require.NoError(t, err)
	assert.Equal(t, []int{u1.Id}, ids, "full 11-digit phone must match ONLY its exact bound account, not other phones sharing last 4 digits")

	// +86 format works too:
	ids, err = FindUserIDsByKeyword("+8613888881234", 200)
	require.NoError(t, err)
	assert.Equal(t, []int{u1.Id}, ids)

	// Unbound full phone -> empty result (NOT fallback to all users or numeric user_id!):
	ids, err = FindUserIDsByKeyword("13700000000", 200)
	require.NoError(t, err)
	assert.Empty(t, ids, "unbound full phone must return empty set")

	// 2) Tail fragment "1234" -> matches BOTH u1 and u2 via subject_masked:
	ids, err = FindUserIDsByKeyword("1234", 200)
	require.NoError(t, err)
	assert.Contains(t, ids, u1.Id)
	assert.Contains(t, ids, u2.Id)
	assert.NotContains(t, ids, u3.Id)

	// 3) Masked pattern "138****1234" -> matches only u1:
	ids, err = FindUserIDsByKeyword("138****1234", 200)
	require.NoError(t, err)
	assert.Equal(t, []int{u1.Id}, ids)

	// 4) Plain username/email still works (no regression):
	ids, err = FindUserIDsByKeyword("uMobile003", 200)
	require.NoError(t, err)
	assert.Equal(t, []int{u3.Id}, ids)

	// 5) LogFilter.apply with phone Username or UserKeyword filters logs by user_id (never LIKE phone on logs table):
	now := time.Now().Unix()
	require.NoError(t, DB.Create(&Log{UserId: u1.Id, Username: u1.Username, CreatedAt: now, Type: LogTypeConsume, Quota: 100, ModelName: "m-a", RequestId: "r-u1-1"}).Error)
	require.NoError(t, DB.Create(&Log{UserId: u2.Id, Username: u2.Username, CreatedAt: now, Type: LogTypeConsume, Quota: 200, ModelName: "m-b", RequestId: "r-u2-1"}).Error)

	// Admin filter by full phone in UserKeyword -> only u1's log:
	l1, total, err := GetUserLogs(0, LogFilter{UserKeyword: "13888881234"}, 0, 20)
	// GetUserLogs adds its own user_id filter, so use GetAllLogs for admin cross-user:
	_ = l1
	_ = total
	_ = err
	adminLogs, adminTotal, err := GetAllLogs(LogFilter{UserKeyword: "13888881234", StartTimestamp: now - 60}, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, adminTotal, "phone keyword must match only user u1's log")
	require.Len(t, adminLogs, 1)
	assert.Equal(t, u1.Id, adminLogs[0].UserId)

	// Stat query SumLogStats with phone UserKeyword also narrows sum(quota):
	stat, err := SumLogStats(LogFilter{UserKeyword: "13888881234", StartTimestamp: now - 60}, 0, t.Context())
	require.NoError(t, err)
	assert.Equal(t, 100, stat.Quota, "top-of-page stat card must match the filtered phone user's usage")

	// Admin filter via `username` param with full phone also resolves by phone:
	adminLogs2, total2, err := GetAllLogs(LogFilter{Username: "13888881234", StartTimestamp: now - 60}, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total2)
	assert.Equal(t, u1.Id, adminLogs2[0].UserId)

	// 6) AttachMobileDisplayToLogs fills masked phone on admin views; personal view stays untouched:
	FormatRootLogs(adminLogs)
	assert.Equal(t, "+86138****1234", adminLogs[0].Username, "admin log user column shows masked phone")
	assert.Equal(t, "m-a", adminLogs[0].ModelName, "other columns untouched")

	// Original DB log row still has original username (not overwritten in DB):
	var dbLog Log
	require.NoError(t, DB.Where("request_id = ?", "r-u1-1").First(&dbLog).Error)
	assert.Equal(t, u1.Username, dbLog.Username, "database logs.username is never modified or backfilled with phone")

	// Personal view (GetUserLogs -> formatUserLogs) leaves username unchanged for the user themselves:
	personalLogs, _, err := GetUserLogs(u1.Id, LogFilter{StartTimestamp: now - 60}, 0, 20)
	require.NoError(t, err)
	require.NotEmpty(t, personalLogs)
	assert.Equal(t, u1.Username, personalLogs[0].Username, "personal view keeps normal username")
}
