package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupCascadeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &UserSubscription{}, &SiteSubscriptionPoolMeta{}, &SiteUserRemindPref{}))
	return db
}

func TestUserSubscriptionBeforeDeleteCleansPoolMeta(t *testing.T) {
	db := setupCascadeTestDB(t)

	// Seed 3 subscriptions, two with meta rows
	subs := []UserSubscription{
		{Id: 101, UserId: 1, SiteKey: "workbuddy", Status: "active", AmountTotal: 1000},
		{Id: 102, UserId: 1, SiteKey: "workbuddy", Status: "active", AmountTotal: 2000},
		{Id: 103, UserId: 1, SiteKey: "workbuddy", Status: "active", AmountTotal: 3000},
	}
	require.NoError(t, db.Create(&subs).Error)
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: 101, SiteKey: "workbuddy", PoolKind: "subscription"}).Error)
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: 102, SiteKey: "workbuddy", PoolKind: "topup"}).Error)

	// Case 1: Where condition delete (AdminDeleteUserSubscription pattern)
	require.NoError(t, db.Where("id = ?", 101).Delete(&UserSubscription{}).Error)
	var meta101 int64
	db.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", 101).Count(&meta101)
	assert.Equal(t, int64(0), meta101, "deleted subscription's meta must be removed")

	// Surviving subscription's meta must remain untouched
	var meta102 int64
	db.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", 102).Count(&meta102)
	assert.Equal(t, int64(1), meta102, "surviving subscription's meta must not be deleted")

	// Case 2: Primary key delete on struct instance
	require.NoError(t, db.Delete(&UserSubscription{Id: 102}).Error)
	var meta102After int64
	db.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", 102).Count(&meta102After)
	assert.Equal(t, int64(0), meta102After, "struct primary-key delete must clean meta")

	// Case 3: Delete with transaction (same tx)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return tx.Where("id IN ?", []int{103}).Delete(&UserSubscription{}).Error
	}))
	var subsLeft int64
	db.Model(&UserSubscription{}).Count(&subsLeft)
	assert.Equal(t, int64(0), subsLeft)
}

func TestUserHardDeleteCleansRemindPrefsSoftDeleteKeeps(t *testing.T) {
	db := setupCascadeTestDB(t)
	u1 := User{Id: 201, Username: "user201", AffCode: "aff201"}
	u2 := User{Id: 202, Username: "user202", AffCode: "aff202"}
	require.NoError(t, db.Create(&u1).Error)
	require.NoError(t, db.Create(&u2).Error)
	require.NoError(t, db.Create(&SiteUserRemindPref{UserId: 201, SiteKey: "workbuddy", RemindOff: true}).Error)
	require.NoError(t, db.Create(&SiteUserRemindPref{UserId: 202, SiteKey: "workbuddy", RemindOff: true}).Error)

	// Soft delete u1: prefs must survive
	require.NoError(t, db.Delete(&User{Id: 201}).Error)
	var pref201 int64
	db.Model(&SiteUserRemindPref{}).Where("user_id = ?", 201).Count(&pref201)
	assert.Equal(t, int64(1), pref201, "soft delete should keep reminder prefs")

	// Hard delete u1: prefs removed, u2 prefs untouched
	require.NoError(t, db.Unscoped().Delete(&User{Id: 201}).Error)
	db.Model(&SiteUserRemindPref{}).Where("user_id = ?", 201).Count(&pref201)
	assert.Equal(t, int64(0), pref201, "hard delete must remove reminder prefs")
	var pref202 int64
	db.Model(&SiteUserRemindPref{}).Where("user_id = ?", 202).Count(&pref202)
	assert.Equal(t, int64(1), pref202, "other users' prefs must remain")
}

func TestCascadeSafeWhenNoConditionAndBulk(t *testing.T) {
	db := setupCascadeTestDB(t)
	// Bulk delete via Where("user_id IN ?", ...) without explicit PK in Dest
	require.NoError(t, db.Create([]UserSubscription{
		{Id: 301, UserId: 5, SiteKey: "workbuddy", Status: "active"},
		{Id: 302, UserId: 6, SiteKey: "workbuddy", Status: "active"},
	}).Error)
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: 301, SiteKey: "workbuddy", PoolKind: "topup"}).Error)
	require.NoError(t, db.Create(&SiteSubscriptionPoolMeta{UserSubscriptionId: 302, SiteKey: "workbuddy", PoolKind: "topup"}).Error)

	require.NoError(t, db.Where("user_id = ?", 5).Delete(&UserSubscription{}).Error)
	var c301, c302 int64
	db.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", 301).Count(&c301)
	db.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", 302).Count(&c302)
	assert.Equal(t, int64(0), c301)
	assert.Equal(t, int64(1), c302)
}
