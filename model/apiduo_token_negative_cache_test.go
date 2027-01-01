package model

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// sqlCounterProbe counts SELECT queries issued against tokens table.
type tokenNegSQLCounter struct {
	reads atomic.Int64
}

func (p *tokenNegSQLCounter) Name() string { return "test:token_neg_sql_counter" }
func (p *tokenNegSQLCounter) Initialize(db *gorm.DB) error {
	return db.Callback().Query().Before("gorm:query").Register(p.Name(), func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "tokens") || tx.Statement.Table == "tokens" {
			p.reads.Add(1)
		}
	})
}

func setupTokenNegativeCacheTest(t *testing.T, withRedis bool) (*gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	prevDB := DB
	prevRedisEnabled := common.RedisEnabled
	prevRDB := common.RDB
	prevCrypto := common.CryptoSecret

	tokenNegMu.Lock()
	tokenNegLocal = make(map[string]tokenNegEntry, 1024)
	tokenNegMu.Unlock()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Token{}))
	DB = db

	common.CryptoSecret = "test-crypto-secret-for-negative-cache"
	var mr *miniredis.Miniredis
	if withRedis {
		mr = miniredis.RunT(t)
		common.RedisEnabled = true
		common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	} else {
		common.RedisEnabled = false
		common.RDB = nil
	}

	t.Cleanup(func() {
		DB = prevDB
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.CryptoSecret = prevCrypto
		if prevRDB != nil {
			_ = prevRDB.Close()
		}
		tokenNegMu.Lock()
		tokenNegLocal = make(map[string]tokenNegEntry, 1024)
		tokenNegMu.Unlock()
		sqlDB, e := db.DB()
		if e == nil {
			_ = sqlDB.Close()
		}
	})
	return db, mr
}

func TestP0bTokenNegativeCacheAbsorbsRepeatedMissesWithoutDB(t *testing.T) {
	for _, withRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%v", withRedis), func(t *testing.T) {
			db, _ := setupTokenNegativeCacheTest(t, withRedis)
			probe := &tokenNegSQLCounter{}
			require.NoError(t, db.Use(probe))

			const missKey = "sk-nonexistent-bruteforce-probe-abc123"
			// First lookup: hits DB and records negative cache.
			_, err := GetTokenByKey(missKey, false)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			firstReads := probe.reads.Load()
			require.Greater(t, firstReads, int64(0), "first lookup must hit DB")

			// Subsequent 20 lookups: must be served by negative cache with ZERO additional DB reads.
			for i := 0; i < 20; i++ {
				_, err = GetTokenByKey(missKey, false)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			assert.Equal(t, firstReads, probe.reads.Load(), "negative cache must prevent repeated DB reads for missing key")

			// Different random keys are distinct negatives (not blanket-blocked without checking):
			// second distinct key still hits DB once.
			_, err = GetTokenByKey("sk-another-miss-key-999", false)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			assert.Greater(t, probe.reads.Load(), firstReads)
		})
	}
}

func TestP0bTokenNegativeCacheInvalidatedImmediatelyOnTokenInsert(t *testing.T) {
	db, _ := setupTokenNegativeCacheTest(t, true)

	const futureKey = "newtokenfuturekey1234567890abcdef"
	// Pre-populate negative cache entry (e.g. attacker guessed this key right before user created it).
	_, err := GetTokenByKey(futureKey, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.True(t, negCacheGet(context.Background(), futureKey), "negative entry must be cached after miss")

	// User creates a token with that exact key.
	tok := &Token{
		UserId:       101,
		Key:          futureKey,
		Status:       common.TokenStatusEnabled,
		RemainQuota:  100000,
		UnlimitedQuota: false,
	}
	require.NoError(t, db.Create(tok).Error)

	// Negative cache must be cleared immediately by GORM hook, and token resolves successfully.
	assert.False(t, negCacheGet(context.Background(), futureKey), "creating token must immediately clear negative cache marker")
	got, err := GetTokenByKey(futureKey, false)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, tok.Id, got.Id)
}

func TestP0bTokenNegativeCacheDoesNotCacheDisabledOrExhaustedTokens(t *testing.T) {
	db, _ := setupTokenNegativeCacheTest(t, false)

	// Disabled token exists in DB -> GetTokenByKey returns it; ValidateUserToken rejects due to Status,
	// and MUST NOT poison negative cache (enabling it later must work immediately without TTL delay).
	keyStr := "disabledtokenkey1234567890123456"
	tok := &Token{UserId: 102, Key: keyStr, Status: common.TokenStatusDisabled, RemainQuota: 5000}
	require.NoError(t, db.Create(tok).Error)

	got, err := GetTokenByKey(keyStr, false)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, got.Status)
	assert.False(t, negCacheGet(context.Background(), keyStr), "disabled token must not be negative-cached")

	// Enable directly in DB (simulating admin action): next GetTokenByKey sees updated row.
	require.NoError(t, db.Model(&Token{}).Where("id = ?", tok.Id).Update("status", common.TokenStatusEnabled).Error)
	got2, err := GetTokenByKey(keyStr, false)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusEnabled, got2.Status)
}
