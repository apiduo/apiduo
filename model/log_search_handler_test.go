package model_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClickHouseLogSearchSelfHandler(t *testing.T) {
	model.SetupClickHouseLogSearchForTest(t)
	now := time.Now().Unix()
	start := now - operation_setting.GetLogSetting().MaxRangeSeconds()
	rows := []model.Log{
		{UserId: 7, CreatedAt: now, RequestId: "latest"},
		{UserId: 7, CreatedAt: now - 1, RequestId: "previous"},
		{UserId: 7, CreatedAt: start - 60, RequestId: "outside"},
		{UserId: 8, CreatedAt: now, RequestId: "foreign"},
	}
	require.NoError(t, model.LOG_DB.Omit("task_event_key").Create(&rows).Error)
	for _, tc := range []struct {
		user  int
		query string
		total int
		first string
	}{
		{7, "", 2, "latest"},
		{7, "&fast_count=true", 2, "latest"},
		{7, "&fast_count=true&p=1000001", 2, ""},
		{6139, "&fast_count=true", 0, ""},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log/self?ps=1"+tc.query, nil)
		ctx.Set("role", common.RoleCommonUser)
		ctx.Set("id", tc.user)
		controller.GetUserLogs(ctx)
		require.Equal(t, http.StatusOK, recorder.Code)
		var body struct {
			Success bool
			Data    struct {
				Total int
				Items []model.Log
			}
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
		require.True(t, body.Success, recorder.Body.String())
		assert.Equal(t, tc.total, body.Data.Total)
		if tc.first == "" {
			assert.Empty(t, body.Data.Items)
		} else {
			require.Len(t, body.Data.Items, 1)
			assert.Equal(t, tc.first, body.Data.Items[0].RequestId)
		}
	}
}
