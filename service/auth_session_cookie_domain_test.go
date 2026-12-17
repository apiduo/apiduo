package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cookieContext() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "https://coding.example.com/api/user/auth/refresh", nil)
	c.Request.Host = "coding.example.com"
	return c, recorder
}

func cookiesByName(recorder *httptest.ResponseRecorder) map[string]*http.Cookie {
	result := make(map[string]*http.Cookie)
	for _, cookie := range recorder.Result().Cookies() {
		result[cookie.Name] = cookie
	}
	return result
}

func TestSessionCookiesCarrySharedDomain(t *testing.T) {
	previousDomain, previousSecure := common.SessionCookieDomain, common.SessionCookieSecure
	common.SessionCookieDomain = "example.com"
	common.SessionCookieSecure = true
	t.Cleanup(func() {
		common.SessionCookieDomain, common.SessionCookieSecure = previousDomain, previousSecure
	})

	c, recorder := cookieContext()
	WriteRefreshCookie(c, "sid.refresh-secret")
	// The session lookup against an uninitialised DB simply keeps the default TTL.
	cookies := cookiesByName(recorder)
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		cookie := cookies[name]
		require.NotNil(t, cookie, name)
		assert.Equal(t, "example.com", cookie.Domain)
		assert.True(t, cookie.Secure)
		assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
		assert.Greater(t, cookie.MaxAge, 0)
	}
	assert.Equal(t, "/api/user/auth", cookies[RefreshCookieName].Path)
	assert.True(t, cookies[RefreshCookieName].HttpOnly)
	assert.Equal(t, "/", cookies[SessionHintCookieName].Path)
	assert.False(t, cookies[SessionHintCookieName].HttpOnly)

	clearCtx, clearRecorder := cookieContext()
	ClearRefreshCookie(clearCtx)
	cleared := cookiesByName(clearRecorder)
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		cookie := cleared[name]
		require.NotNil(t, cookie, name)
		assert.Equal(t, "example.com", cookie.Domain)
		assert.Equal(t, "", cookie.Value)
		assert.Equal(t, -1, cookie.MaxAge)
		assert.True(t, cookie.Secure)
		assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
	}
}

func TestSessionCookiesStayHostOnlyWithoutSharedDomain(t *testing.T) {
	previousDomain, previousSecure := common.SessionCookieDomain, common.SessionCookieSecure
	common.SessionCookieDomain = ""
	common.SessionCookieSecure = false
	t.Cleanup(func() {
		common.SessionCookieDomain, common.SessionCookieSecure = previousDomain, previousSecure
	})

	c, recorder := cookieContext()
	WriteRefreshCookie(c, "sid.refresh-secret")
	cookies := cookiesByName(recorder)
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		cookie := cookies[name]
		require.NotNil(t, cookie, name)
		assert.Empty(t, cookie.Domain)
		assert.Empty(t, cookie.Secure)
	}
}
