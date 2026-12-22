package router

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogCleanupEstimateRootAndScope(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.Log{}, &model.SystemTask{}))
	r := gin.New()
	SetApiRouter(r)
	for _, tc := range []struct {
		name, scope  string
		role, status int
	}{
		{"admin", "ops:read", common.RoleAdminUser, 403},
		{"wrong", "profile:read", common.RoleRootUser, 403},
		{"allowed", "ops:read", common.RoleRootUser, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, model.DB.Create(&user).Error)
			suffix, err := common.GenerateRandomCharsKey(43)
			require.NoError(t, err)
			raw := model.AccessTokenPrefix + suffix
			token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
			require.NoError(t, token.SetScopes([]string{tc.scope}))
			require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/api/system-task/log-cleanup/estimate?target_timestamp=1", nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			r.ServeHTTP(rec, req)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.status == 200 {
				assert.Contains(t, rec.Body.String(), "estimated_rows")
				rec = httptest.NewRecorder()
				req = httptest.NewRequest("POST", "/api/system-task/log-cleanup?target_timestamp=1", nil)
				req.Header.Set("Authorization", "Bearer "+raw)
				r.ServeHTTP(rec, req)
				assert.Equal(t, 403, rec.Code)
			}
		})
	}
	var n int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Count(&n).Error)
	assert.Zero(t, n)
}
