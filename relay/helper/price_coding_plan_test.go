package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Coding Plan 令牌的订阅额度是固定 quota：组倍率与个人折扣不能改变它的实际消耗速度。
func TestHandleGroupRatioCodingPlanTokenIgnoresGroupRatio(t *testing.T) {
	gin.SetMode(gin.TestMode)

	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	savedGroupRatio := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(savedGroupRatio))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"group_ratio_setting.group_ratio": `{"default":1,"coding":2.5}`,
	}))

	// 对照：普通请求走 coding 分组时组倍率生效。
	plainContext, _ := gin.CreateTestContext(nil)
	plain := HandleGroupRatio(plainContext, &relaycommon.RelayInfo{UserGroup: "default", UsingGroup: "coding"})
	assert.InDelta(t, 2.5, plain.GroupRatio, 0.0001)

	// Coding 令牌：倍率固定 1.0，不带个人特价。
	codingContext, _ := gin.CreateTestContext(nil)
	codingContext.Set(model.CodingPlanTokenContextKey, 7)
	coding := HandleGroupRatio(codingContext, &relaycommon.RelayInfo{UserGroup: "default", UsingGroup: "coding"})
	assert.InDelta(t, 1.0, coding.GroupRatio, 0.0001)
	assert.False(t, coding.HasSpecialRatio)
	assert.InDelta(t, -1.0, coding.GroupSpecialRatio, 0.0001)
}
