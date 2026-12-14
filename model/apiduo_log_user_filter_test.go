package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 管理员按用户 ID 筛日志：UserId 为正数才拼条件。
// 0 表示「没填」，绝不能变成 logs.user_id = 0 —— 那会把整页日志变成空。
func TestLogFilterUserIdAppliesToQuery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DryRun: true})
	require.NoError(t, err)

	var logs []*Log
	render := func(filter LogFilter) *gorm.Statement {
		tx, err := filter.apply(db.Model(&Log{}))
		require.NoError(t, err)
		return tx.Find(&logs).Statement
	}

	withUser := render(LogFilter{UserId: 42})
	assert.Contains(t, withUser.SQL.String(), "logs.user_id = ?")
	assert.Contains(t, withUser.Vars, 42)

	noUser := render(LogFilter{})
	assert.NotContains(t, noUser.SQL.String(), "logs.user_id")
}
