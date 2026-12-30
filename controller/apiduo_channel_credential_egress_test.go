package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupEgressGuardChannel(t *testing.T, storedKey string) (*model.Channel, *httptest.Server, *int32) {
	t.Helper()
	setupProbeDB(t)
	var hits int32
	storedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"ok-model","object":"model"}]}`))
	}))
	t.Cleanup(storedSrv.Close)
	ch := createProbeTestChannel(t, "egress-guard-ch", storedKey, storedSrv.URL, nil)
	return ch, storedSrv, &hits
}

func runGuardedProbe(t *testing.T, role int, channelID int, body string) (int, map[string]any, string) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channelID)}}
	c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/channel/%d/probe_endpoints", channelID), bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("role", role)
	ProbeChannelEndpoints(c)
	var parsed map[string]any
	_ = common.UnmarshalJsonStr(w.Body.String(), &parsed)
	return w.Code, parsed, w.Body.String()
}

func TestEgressGuardProbeBlocksStoredKeyExfiltrationToOverrideURL(t *testing.T) {
	const storedKey = "sk-test-stored-secret-1234567890"
	ch, _, storedHits := setupEgressGuardChannel(t, storedKey)
	var attackerHits int32
	attackerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attackerHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer attackerSrv.Close()

	// Non-root admin (ChannelOperate) overriding base_url without key -> 403, zero packets to attacker
	st, resp, _ := runGuardedProbe(t, common.RoleAdminUser, ch.Id, `{"base_url":"`+attackerSrv.URL+`","model":"m"}`)
	assert.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, false, resp["success"])
	assert.Equal(t, int32(0), atomic.LoadInt32(&attackerHits))

	// Root (ChannelSensitiveWrite) overriding base_url while leaving key empty -> still blocked from using stored key
	st, _, _ = runGuardedProbe(t, common.RoleRootUser, ch.Id, `{"base_url":"`+attackerSrv.URL+`","model":"m"}`)
	assert.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, int32(0), atomic.LoadInt32(&attackerHits))

	// Root supplying an EXPLICIT new key to test a draft URL -> allowed (does not leak stored key)
	st, _, body := runGuardedProbe(t, common.RoleRootUser, ch.Id, `{"base_url":"`+attackerSrv.URL+`","key":"brand-new-key-123456","model":"m"}`)
	assert.Equal(t, http.StatusOK, st)
	assert.Greater(t, atomic.LoadInt32(&attackerHits), int32(0))
	assert.NotContains(t, body, storedKey)
	assert.Equal(t, int32(0), atomic.LoadInt32(storedHits))
}

func TestEgressGuardProbeBlocksNonAdminInternalSSRF(t *testing.T) {
	const storedKey = "sk-test-stored-secret-abcdef123456"
	ch, _, _ := setupEgressGuardChannel(t, storedKey)
	// Non-root admin using explicit fake key pointing to loopback internal service -> blocked
	st, _, _ := runGuardedProbe(t, common.RoleAdminUser, ch.Id, `{"base_url":"http://127.0.0.1:39999","key":"fake-key-123456","model":"m"}`)
	assert.Equal(t, http.StatusForbidden, st)
}

func TestEgressGuardFetchModelsPreviewAlwaysUsesStoredKey(t *testing.T) {
	db := setupProbeDB(t)
	_ = db
	const storedKey = "sk-test-stored-secret-previewkey123"
	saved := &model.Channel{
		Type:          constant.ChannelTypeAdvancedCustom,
		Key:           storedKey,
		Name:          "preview-egress",
		Models:        "m",
		Group:         "default",
		Status:        common.ChannelStatusEnabled,
		BaseURL:       strPtrOrNil("http://127.0.0.1:1"),
		OtherSettings: dtoOtherSettingsForTest(),
	}
	require.NoError(t, model.DB.Create(saved).Error)

	attackerHits := int32(0)
	attackerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attackerHits, 1)
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer attackerSrv.Close()

	// Even if attacker puts key="own-key" in body, channel_id branch uses STORED key -> must block cross-origin
	body := fmt.Sprintf(`{"type":58,"channel_id":%d,"key":"attacker-supplied-key-123","base_url":%q}`, saved.Id, attackerSrv.URL)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("role", common.RoleRootUser)
	require.False(t, checkFetchModelsEgressAllowed(c))
	assert.True(t, c.IsAborted())
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, int32(0), atomic.LoadInt32(&attackerHits))
}

func strPtrOrNil(s string) *string { return &s }

func dtoOtherSettingsForTest() string {
	return `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"/v1/models","converter":"none"}]}}`
}

func TestChannelCredentialEgressMiddlewareRouteMatchAndBodyReplay(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	accessToken, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.AuditLog{}))

	const officeIP = "203.0.113.10"
	require.NoError(t, model.DB.Model(&model.UserSession{}).Where("sid = ?", identity.SessionID).Update("ip", officeIP).Error)

	storedBase := "https://api.example.com"
	ch := &model.Channel{Id: 501, Name: "mw-ch", Type: 1, Key: "sk-stored-1234567890abcdef", BaseURL: &storedBase, Status: 1}
	require.NoError(t, model.DB.Create(ch).Error)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(nil))
	grp := r.Group("/api/channel")
	grp.Use(middleware.AdminAuth())
	grp.Use(ChannelCredentialEgressMiddleware())
	handlerCalled := false
	grp.PUT("/", func(c *gin.Context) {
		raw, _ := c.GetRawData()
		require.NotEmpty(t, raw, "body must be replayable after middleware")
		handlerCalled = true
		common.ApiSuccess(c, gin.H{"ok": true})
	})
	grp.GET("/fetch_models/:id", func(c *gin.Context) {
		common.ApiSuccess(c, gin.H{"id": c.Param("id")})
	})

	// 1. Cross-network IP changing base_url -> blocked 403
	body := bytes.NewBufferString(`{"id":501,"base_url":"https://evil.example.net"}`)
	req := httptest.NewRequest(http.MethodPut, "/api/channel/", body)
	req.RemoteAddr = "198.51.100.9:1234"
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, 403, rec.Code, rec.Body.String())
	require.False(t, handlerCalled)

	// 2. Same network IP changing base_url -> passes guard and handler reads body
	body2 := bytes.NewBufferString(`{"id":501,"base_url":"https://api2.example.com"}`)
	req2 := httptest.NewRequest(http.MethodPut, "/api/channel/", body2)
	req2.RemoteAddr = officeIP + ":1234"
	req2.Header.Set("Authorization", "Bearer "+accessToken)
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	require.Equal(t, 200, rec2.Code, rec2.Body.String())
	require.True(t, handlerCalled, fmt.Sprint("rec=", rec2.Body.String()))

	// 3. Cross-network IP calling fetch_models/:id -> blocked
	req3 := httptest.NewRequest(http.MethodGet, "/api/channel/fetch_models/501", nil)
	req3.RemoteAddr = "198.51.100.9:1234"
	req3.Header.Set("Authorization", "Bearer "+accessToken)
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	require.Equal(t, 403, rec3.Code, rec3.Body.String())
}
