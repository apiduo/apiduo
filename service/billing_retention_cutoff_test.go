package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 月末（29/30/31 日）减月份时不能把不存在的日期归一进当月，否则 cutoff 会
// 变成当月并把应保留的上一个月账单整月删掉。
func TestBillingRetentionCutoffMonthEnd(t *testing.T) {
	cst := time.FixedZone("CST", billingZoneOffset)
	cases := []struct {
		now    time.Time
		months int
		want   string
	}{
		{time.Date(2026, 3, 31, 12, 0, 0, 0, cst), 2, "2026-02"},
		{time.Date(2026, 5, 31, 23, 30, 0, 0, cst), 2, "2026-04"},
		{time.Date(2026, 3, 31, 12, 0, 0, 0, cst), 6, "2025-10"},
		{time.Date(2024, 3, 31, 12, 0, 0, 0, cst), 2, "2024-02"}, // 闰年同样不能溢出
		{time.Date(2026, 1, 31, 12, 0, 0, 0, cst), 6, "2025-08"},
		{time.Date(2026, 3, 1, 0, 0, 0, 0, cst), 2, "2026-02"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, billingRetentionCutoff(tc.now, tc.months), tc.now.Format(time.RFC3339))
	}
}
