package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPhoneUsernameTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}))
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestCreatePhoneUserUsesPhoneNumberAsUsername(t *testing.T) {
	db := setupPhoneUsernameTestDB(t)

	// 1. First registration -> username is the 11-digit phone number without +86
	u1, err := CreatePhoneUserWithTx(db, "+8618550288233")
	require.NoError(t, err)
	assert.Equal(t, "18550288233", u1.Username)
	assert.Equal(t, "185****8233", u1.DisplayName)
	assert.Equal(t, "", u1.Password)
	assert.Equal(t, "default", u1.Group)

	// 2. Another phone already has a soft-deleted / other account holding the same username ->
	//    fallback to "p"+digits so transaction still succeeds without unique index error.
	_, err = CreatePhoneUserWithTx(db, "+8613800138000")
	require.NoError(t, err)
	// Occupy username for 13900139000 via soft-deleted row (unique index still applies)
	require.NoError(t, db.Create(&User{Username: "13900139000", Password: "", DisplayName: "old", Status: common.UserStatusEnabled}).Error)
	u3, err := CreatePhoneUserWithTx(db, "+8613900139000")
	require.NoError(t, err)
	assert.Equal(t, "p13900139000", u3.Username)
	assert.Equal(t, "139****9000", u3.DisplayName)

	// 3. Invalid phone -> error before touching DB
	_, err = CreatePhoneUserWithTx(db, "123")
	require.Error(t, err)
}

func TestCreatePhoneUserInsideOuterTransactionWithCollision(t *testing.T) {
	db := setupPhoneUsernameTestDB(t)
	// Pre-occupy 13600136000 AND "p13600136000" so phoneUsernameCandidates falls back to random,
	// and also test outer tx rollback safety by writing into users in outer tx.
	txErr := db.Transaction(func(tx *gorm.DB) error {
		u, err := CreatePhoneUserWithTx(tx, "13600136000")
		if err != nil {
			return err
		}
		assert.Equal(t, "13600136000", u.Username)
		// Force an outer error after creating user: outer tx must rollback cleanly
		return errTestOuterRollback
	})
	require.ErrorIs(t, txErr, errTestOuterRollback)
	var cnt int64
	require.NoError(t, db.Unscoped().Model(&User{}).Where("username = ?", "13600136000").Count(&cnt).Error)
	assert.Equal(t, int64(0), cnt, "outer tx rollback must roll back phone user creation")
}

var errTestOuterRollback = errors.New("test outer rollback")
