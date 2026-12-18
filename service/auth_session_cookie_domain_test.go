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

// sharedCookie returns the Set-Cookie carrying the shared Domain attribute.
func sharedCookie(recorder *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == name && cookie.Domain != "" {
			return cookie
		}
	}
	return nil
}

// legacyHostOnlyClear returns the expired host-only Set-Cookie (no Domain)
// emitted alongside the shared cookie so pre-migration copies get removed.
func legacyHostOnlyClear(recorder *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == name && cookie.Domain == "" && cookie.Value == "" && cookie.MaxAge == -1 {
			return cookie
		}
	}
	return nil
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
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		cookie := sharedCookie(recorder, name)
		require.NotNil(t, cookie, name)
		assert.Equal(t, "example.com", cookie.Domain)
		assert.True(t, cookie.Secure)
		assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
		assert.Greater(t, cookie.MaxAge, 0)
		// Existing host-only cookies would otherwise shadow the shared one (sent first).
		legacy := legacyHostOnlyClear(recorder, name)
		require.NotNil(t, legacy, "legacy host-only clear "+name)
		assert.Equal(t, cookie.Path, legacy.Path)
		assert.Equal(t, cookie.HttpOnly, legacy.HttpOnly)
		assert.True(t, legacy.Secure)
		assert.Equal(t, http.SameSiteStrictMode, legacy.SameSite)
	}
	refresh := sharedCookie(recorder, RefreshCookieName)
	assert.Equal(t, "/api/user/auth", refresh.Path)
	assert.True(t, refresh.HttpOnly)
	hint := sharedCookie(recorder, SessionHintCookieName)
	assert.Equal(t, "/", hint.Path)
	assert.False(t, hint.HttpOnly)
	assert.Len(t, recorder.Result().Cookies(), 4)

	clearCtx, clearRecorder := cookieContext()
	ClearRefreshCookie(clearCtx)
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		cookie := sharedCookie(clearRecorder, name)
		require.NotNil(t, cookie, name)
		assert.Equal(t, "example.com", cookie.Domain)
		assert.Equal(t, "", cookie.Value)
		assert.Equal(t, -1, cookie.MaxAge)
		assert.True(t, cookie.Secure)
		assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
		legacy := legacyHostOnlyClear(clearRecorder, name)
		require.NotNil(t, legacy, "legacy host-only clear "+name)
		assert.Equal(t, cookie.Path, legacy.Path)
		assert.Equal(t, cookie.HttpOnly, legacy.HttpOnly)
	}
	assert.Len(t, clearRecorder.Result().Cookies(), 4)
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
	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 2, "no legacy clear cookies when shared domain is off")
	for _, name := range []string{RefreshCookieName, SessionHintCookieName} {
		found := false
		for _, cookie := range cookies {
			if cookie.Name != name {
				continue
			}
			found = true
			assert.Empty(t, cookie.Domain)
			assert.False(t, cookie.Secure)
			assert.Greater(t, cookie.MaxAge, 0, "host-only mode never emits the expired clear copy")
		}
		assert.True(t, found, name)
	}
}

func TestReissueSessionHintCookieOnlyWhenRefreshCarriesNoHint(t *testing.T) {
	previousDomain, previousSecure := common.SessionCookieDomain, common.SessionCookieSecure
	common.SessionCookieDomain = "example.com"
	common.SessionCookieSecure = true
	t.Cleanup(func() {
		common.SessionCookieDomain, common.SessionCookieSecure = previousDomain, previousSecure
	})

	c, recorder := cookieContext()
	c.Request.AddCookie(&http.Cookie{Name: RefreshCookieName, Value: "sid.refresh-secret"})
	ReissueSessionHintCookieIfMissing(c)
	hint := sharedCookie(recorder, SessionHintCookieName)
	require.NotNil(t, hint)
	assert.Equal(t, SessionHintCookieValue, hint.Value)
	assert.Equal(t, "/", hint.Path)
	assert.False(t, hint.HttpOnly)
	assert.True(t, hint.Secure)
	assert.Equal(t, http.SameSiteStrictMode, hint.SameSite)
	assert.Greater(t, hint.MaxAge, 0)
	assert.Nil(t, sharedCookie(recorder, RefreshCookieName), "must not touch the refresh cookie")
	assert.Len(t, recorder.Result().Cookies(), 1)

	withHint, hintRecorder := cookieContext()
	withHint.Request.AddCookie(&http.Cookie{Name: RefreshCookieName, Value: "sid.refresh-secret"})
	withHint.Request.AddCookie(&http.Cookie{Name: SessionHintCookieName, Value: SessionHintCookieValue})
	ReissueSessionHintCookieIfMissing(withHint)
	assert.Empty(t, hintRecorder.Result().Cookies())

	anonymous, anonymousRecorder := cookieContext()
	ReissueSessionHintCookieIfMissing(anonymous)
	assert.Empty(t, anonymousRecorder.Result().Cookies())
}
