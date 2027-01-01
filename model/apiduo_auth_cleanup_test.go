package model

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAuthFlowAndOrphanIdentityBatchedCleanup(t *testing.T) {
	prevDB := DB
	db, err := gorm.Open(sqlite.Open("file:cleanup_batch_test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)

	require.NoError(t, db.AutoMigrate(&AuthFlow{}, &User{}, &UserIdentity{}, &ExternalIdentityClaim{}))
	DB = db
	defer func() {
		DB = prevDB
		_ = sqlDB.Close()
	}()

	now := time.Now()
	oldCutoff := now.Add(-48 * time.Hour)

	// 2,500 expired flows (spans multiple 2,000-row batches) + 3 live unconsumed flows + 3 recently consumed.
	for i := 0; i < 2500; i++ {
		require.NoError(t, db.Create(&AuthFlow{
			TokenHash: sprintfHash(i), Purpose: "test", CreatedAt: oldCutoff,
			ExpiresAt: now.Add(-25 * time.Hour),
		}).Error)
	}
	threeIDs := []string{"live1", "live2", "live3"}
	for _, id := range threeIDs {
		require.NoError(t, db.Create(&AuthFlow{
			TokenHash: id, Purpose: "test", CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}).Error)
	}

	require.NoError(t, DeleteExpiredAuthFlows(now))
	var remaining int64
	require.NoError(t, db.Model(&AuthFlow{}).Count(&remaining).Error)
	assert.EqualValues(t, 3, remaining, "only unexpired flows must survive batched cleanup")

	// Orphan identities: 2 old orphan rows + 1 recent orphan (<24h) + 1 real user identity.
	u := User{Username: "realuser", Password: "x", Status: 1, Group: "default"}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&UserIdentity{UserId: u.Id, Provider: AuthIdentityProviderMobile, Namespace: "", SubjectHash: "h1", CreatedAt: oldCutoff}).Error)
	require.NoError(t, db.Create(&UserIdentity{UserId: 999901, Provider: AuthIdentityProviderMobile, Namespace: "", SubjectHash: "h2", CreatedAt: oldCutoff}).Error)
	require.NoError(t, db.Create(&UserIdentity{UserId: 999902, Provider: AuthIdentityProviderMobile, Namespace: "", SubjectHash: "h3", CreatedAt: oldCutoff}).Error)
	recentOrphan := UserIdentity{UserId: 999903, Provider: AuthIdentityProviderMobile, Namespace: "", SubjectHash: "h4", CreatedAt: time.Now()}
	require.NoError(t, db.Create(&recentOrphan).Error)

	deleted, err := CleanupOrphanUserIdentities()
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted, "only >24h orphan rows must be deleted")
	var survivors []UserIdentity
	require.NoError(t, db.Order("id").Find(&survivors).Error)
	require.Len(t, survivors, 2)
	assert.Equal(t, u.Id, survivors[0].UserId, "real user identity must survive")
	assert.EqualValues(t, 999903, survivors[1].UserId, "recent <24h orphan protected by age guard must survive")
}

func sprintfHash(i int) string {
	return string(rune('a'+i%26)) + string(rune('A'+i%26)) + string(rune('0'+i%10)) + time.Duration(i).String()
}
