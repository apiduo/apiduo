package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingErrorQuotaExcludedFromLiveAndIssuedSummaries(t *testing.T) {
	db := newLogStatsTestDB(t)
	previous := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { common.SetLogDatabaseType(previous) })
	require.NoError(t, db.AutoMigrate(&BillingStatementLine{}))
	require.NoError(t, db.Create(&[]Log{
		{UserId: 7, CreatedAt: 101, ModelName: "m", Group: "vip", Type: LogTypeConsume, Quota: 100000, PromptTokens: 20},
		{UserId: 7, CreatedAt: 102, ModelName: "m", Group: "vip", Type: LogTypeRefund, Quota: 20000},
		{UserId: 7, CreatedAt: 103, ModelName: "m", Group: "vip", Type: LogTypeError, Quota: 9999999, PromptTokens: 3},
	}).Error)

	want := []BillingSummaryRow{{
		ModelName: "m", UseGroup: "vip", Requests: 1, Errors: 1, Refunds: 1, Quota: 80000, InputTokens: 23,
	}}
	draft, err := SummarizeUserLogsForBilling(t.Context(), 7, 100, 200)
	require.NoError(t, err)
	assert.Equal(t, want, draft)
	users, err := SummarizeUserLogsByUser(t.Context(), 100, 200)
	require.NoError(t, err)
	assert.Equal(t, []BillingUserTotal{{UserId: 7, Requests: 1, Errors: 1, Refunds: 1, Quota: 80000}}, users)

	require.NoError(t, db.Create(&[]BillingStatementLine{
		{StatementId: 1, ModelName: "m", UseGroup: "vip", Type: LogTypeConsume, Quota: 100000, InputTokens: 20},
		{StatementId: 1, ModelName: "m", UseGroup: "vip", Type: LogTypeRefund, Quota: -20000},
		{StatementId: 1, ModelName: "m", UseGroup: "vip", Type: LogTypeError, Quota: 9999999, Amount: "19.999998", InputTokens: 3},
	}).Error)
	issued, err := SummarizeBillingStatementLines(1)
	require.NoError(t, err)
	assert.Equal(t, want, issued)
}
