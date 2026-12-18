package model

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupModelUsageDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newLogStatsTestDB(t)
	previous := usageCache
	usageCache = make(map[int]usageCacheEntry)
	t.Cleanup(func() { usageCache = previous })
	return db
}

func TestModelUsageCountsAllConsumptionByWindow(t *testing.T) {
	db := setupModelUsageDB(t)
	now := common.GetTimestamp()
	logs := []Log{
		{ModelName: "main", CreatedAt: now, Type: LogTypeConsume, PromptTokens: 3, CompletionTokens: 2},
		{ModelName: "main", CreatedAt: now, Type: LogTypeConsume, PromptTokens: 4},
		{ModelName: "main", CreatedAt: now, Type: LogTypeError, PromptTokens: 99},
		{ModelName: "failed", CreatedAt: now, Type: LogTypeError},
		{ModelName: "old", CreatedAt: now - 8*86400, Type: LogTypeConsume, PromptTokens: 10},
	}
	for i := range 500 {
		logs = append(logs, Log{ModelName: fmt.Sprintf("tail-%d", i), CreatedAt: now, Type: LogTypeConsume, CompletionTokens: 1})
	}
	require.NoError(t, db.CreateInBatches(logs, 25).Error)

	rows, total, err := GetModelUsage(7)
	require.NoError(t, err)
	require.Len(t, rows, 501)
	assert.Equal(t, ModelUsageRow{ModelName: "main", Tokens: 9, Calls: 2}, rows[0])
	assert.EqualValues(t, 509, total)
	rows, total, err = GetModelUsage(30)
	require.NoError(t, err)
	require.Len(t, rows, 502)
	assert.Equal(t, "old", rows[0].ModelName)
	assert.EqualValues(t, 519, total)

	require.NoError(t, db.Create(&Log{ModelName: "new", CreatedAt: now, Type: LogTypeConsume, PromptTokens: 100}).Error)
	for days, want := range map[int]int64{7: 509, 30: 519} {
		_, total, err := GetModelUsage(days)
		require.NoError(t, err)
		assert.Equal(t, want, total)
	}
}

func TestModelUsageConcurrentMisses(t *testing.T) {
	db := setupModelUsageDB(t)
	require.NoError(t, db.Create(&Log{ModelName: "one", CreatedAt: common.GetTimestamp(), Type: LogTypeConsume, PromptTokens: 3}).Error)
	var queries atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("block_first_usage_query", func(*gorm.DB) {
		if queries.Add(1) == 1 {
			close(started)
			<-release
		}
	}))

	var wg sync.WaitGroup
	read := func(days int) {
		_, total, err := GetModelUsage(days)
		assert.NoError(t, err)
		assert.EqualValues(t, 3, total)
	}
	wg.Go(func() { read(7) })
	<-started
	wg.Go(func() { read(7) })
	done := make(chan struct{})
	wg.Go(func() {
		read(30)
		close(done)
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("30-day query blocked on the 7-day scan")
	}
	close(release)
	wg.Wait()
	assert.EqualValues(t, 2, queries.Load())
}
