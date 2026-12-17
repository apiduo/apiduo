package oauth

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func redirectTestContext(host string, tls bool) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	scheme := "http"
	if tls {
		scheme = "https"
	}
	c.Request = httptest.NewRequest("GET", scheme+"://"+host+"/", nil)
	c.Request.Host = host
	return c
}

func withServerAddress(t *testing.T, address string) {
	t.Helper()
	old := system_setting.ServerAddress
	system_setting.ServerAddress = address
	t.Cleanup(func() { system_setting.ServerAddress = old })
}

func TestRedirectBaseForRequestFullInstanceKeepsServerAddress(t *testing.T) {
	t.Setenv("APIDUO_SURFACE", "")
	t.Setenv("APIDUO_CODING_HOSTS", "")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "")
	withServerAddress(t, "https://main.example.com/")

	assert.Equal(t, "https://main.example.com", RedirectBaseForRequest(redirectTestContext("main.example.com", true)))
	assert.Equal(t, "https://main.example.com", RedirectBaseForRequest(redirectTestContext("anything.example.com", false)))
	assert.Equal(t, "https://main.example.com", RedirectBaseForRequest(nil))
}

func TestRedirectBaseForRequestDualHost(t *testing.T) {
	t.Setenv("APIDUO_SURFACE", "full")
	t.Setenv("APIDUO_CODING_HOSTS", "coding.example.com")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "https://coding.example.com/")
	withServerAddress(t, "https://main.example.com")

	assert.Equal(t, "https://coding.example.com", RedirectBaseForRequest(redirectTestContext("coding.example.com", true)))
	assert.Equal(t, "https://coding.example.com", RedirectBaseForRequest(redirectTestContext("coding.example.com:8443", false)))
	assert.Equal(t, "https://main.example.com", RedirectBaseForRequest(redirectTestContext("main.example.com", true)))
	// A Host header that does not match APIDUO_CODING_HOSTS must never steer redirect_uri.
	assert.Equal(t, "https://main.example.com", RedirectBaseForRequest(redirectTestContext("evil.example.com", true)))
}

func TestRedirectBaseForRequestCodingInstance(t *testing.T) {
	t.Setenv("APIDUO_SURFACE", "coding")
	t.Setenv("APIDUO_CODING_HOSTS", "")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "")
	withServerAddress(t, "https://coding.example.com/")

	assert.Equal(t, "https://coding.example.com", RedirectBaseForRequest(redirectTestContext("coding.example.com", false)))

	// Without ServerAddress the request origin is the last resort.
	system_setting.ServerAddress = ""
	assert.Equal(t, "https://coding.example.com", RedirectBaseForRequest(redirectTestContext("coding.example.com", true)))
	assert.Equal(t, "http://coding.example.com", RedirectBaseForRequest(redirectTestContext("coding.example.com", false)))
}
