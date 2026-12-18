package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetStatusReissuesSessionHintCookieWhenOnlyRefreshCookieArrives(t *testing.T) {
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousMap })
	previousDomain, previousSecure := common.SessionCookieDomain, common.SessionCookieSecure
	common.SessionCookieDomain = "example.com"
	common.SessionCookieSecure = true
	t.Cleanup(func() {
		common.SessionCookieDomain, common.SessionCookieSecure = previousDomain, previousSecure
	})

	requestStatus := func(cookies ...*http.Cookie) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "https://coding.example.com/api/status", nil)
		ctx.Request.Host = "coding.example.com"
		for _, cookie := range cookies {
			ctx.Request.AddCookie(cookie)
		}
		GetStatus(ctx)
		return recorder
	}

	// 只有 HttpOnly Refresh Cookie 时补写脚本可读提示；状态负载本身保持全局字段。
	recorder := requestStatus(&http.Cookie{Name: service.RefreshCookieName, Value: "sid.secret"})
	var payload struct {
		Success bool `json:"success"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 1)
	hint := cookies[0]
	assert.Equal(t, service.SessionHintCookieName, hint.Name)
	assert.Equal(t, service.SessionHintCookieValue, hint.Value)
	assert.Equal(t, "/", hint.Path)
	assert.Equal(t, "example.com", hint.Domain)
	assert.False(t, hint.HttpOnly)
	assert.True(t, hint.Secure)
	assert.Equal(t, http.SameSiteStrictMode, hint.SameSite)
	assert.Greater(t, hint.MaxAge, 0)

	// 提示已在时不再重复下发；匿名请求不带 Refresh Cookie 时什么也不写。
	assert.Empty(t, requestStatus(
		&http.Cookie{Name: service.RefreshCookieName, Value: "sid.secret"},
		&http.Cookie{Name: service.SessionHintCookieName, Value: service.SessionHintCookieValue},
	).Result().Cookies())
	assert.Empty(t, requestStatus().Result().Cookies())
}
