package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/contact_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupContactHTTPTest(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "contact_http.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.ContactRelease{}, &model.BizInquiry{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	model.DB = db

	prevMaster := common.IsMasterNode
	prevTurnstile := common.TurnstileCheckEnabled
	common.IsMasterNode = true
	common.TurnstileCheckEnabled = false

	common.OptionMapRWMutex.Lock()
	prevOpts := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.ResetContactCacheForTest()

	// 使用真实中间件声明的 PAT scope 规则校验
	r := gin.New()
	r.GET("/api/apiduo/contact", GetPublicContactConfig)
	r.POST("/api/apiduo/contact-inquiries", middleware.TurnstileCheck(), CreatePublicContactInquiry)
	// 模拟 RootAuth 路由挂载（PAT 规则通过 root middleware 强制 scope）
	r.GET("/api/apiduo/admin/contact-setting", middleware.RootAuth(), GetContactSettingAdmin)
	r.POST("/api/apiduo/admin/contact-setting/preview", middleware.RootAuth(), PreviewContactDraft)
	r.POST("/api/apiduo/admin/contact-setting/publish", middleware.RootAuth(), PublishContactSetting)
	r.PUT("/api/apiduo/admin/contact-setting/draft", func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("username", "test-root")
		c.Set("role", common.RoleRootUser)
		c.Next()
	}, UpdateContactDraft)

	t.Cleanup(func() {
		model.DB = prevDB
		common.IsMasterNode = prevMaster
		common.TurnstileCheckEnabled = prevTurnstile
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOpts
		common.OptionMapRWMutex.Unlock()
		model.ResetContactCacheForTest()
		common.ResetBrandSitesForTest()
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return r, ""
}

func doJSONReq(r *gin.Engine, method, path, body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	fullPath := path
	if hostHdr, ok := headers["Host"]; ok && hostHdr != "" {
		delete(headers, "Host")
		fullPath = "http://" + hostHdr + path
	}
	req := httptest.NewRequest(method, fullPath, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var parsed map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &parsed)
	return w, parsed
}

func TestPublicContactRolloutGateAndNoPlaceholderLeak(t *testing.T) {
	r, _ := setupContactHTTPTest(t)
	t.Setenv("APIDUO_BRAND_SITES_JSON", `[
	  {"hosts":["apiduo.test"],"public_origin":"https://apiduo.test","site_name":"API DUO","surface":"full"},
	  {"hosts":["other.test"],"public_origin":"https://other.test","site_name":"Other","surface":"coding"}
	]`)
	common.ResetBrandSitesForTest()
	prevAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://apiduo.test"
	t.Cleanup(func() { system_setting.ServerAddress = prevAddr; common.ResetBrandSitesForTest() })

	// 1. 未发布时公开接口绝不返回默认占位邮箱
	w, body := doJSONReq(r, http.MethodGet, "/api/apiduo/contact", "", map[string]string{"Host": "apiduo.test"})
	assert.Equal(t, http.StatusOK, w.Code)
	data := body["data"].(map[string]any)
	assert.Equal(t, false, data["enabled"])
	assert.Equal(t, "main", data["site_key"])

	// 2. 发布主站开启配置（含内部 webhook）
	tree := contact_setting.DefaultTree()
	tree.Global.Fields["enabled"] = true
	tree.Global.Fields["fallback_email"] = "real-support@main.example"
	tree.Global.Fields["inquiries"] = map[string]any{
		"form_enabled": true, "wecom_webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=supersecret", "ip_rate_limit_per_hr": 3,
	}
	// 直接调 model 发布（控制器走同样 model 函数）
	env, err := model.PublishContactDraft(0, "initial publish", "root", &tree)
	require.NoError(t, err)
	require.Equal(t, int64(1), env.Revision)

	w, body = doJSONReq(r, http.MethodGet, "/api/apiduo/contact", "", map[string]string{"Host": "apiduo.test"})
	assert.Equal(t, http.StatusOK, w.Code)
	rawBody := w.Body.String()
	assert.NotContains(t, rawBody, "supersecret")
	assert.NotContains(t, rawBody, "wecom_webhook")
	data = body["data"].(map[string]any)
	assert.Equal(t, true, data["enabled"])
	assert.Equal(t, "real-support@main.example", data["fallback_email"])
	assert.Equal(t, "main", data["site_key"])

	// 3. 非主站 Host（other.test）请求公开接口：即便它在 sites 里配了配置也不下发！
	otherLayer := contact_setting.Layer{
		Fields: map[string]any{"enabled": true},
		Sections: map[string]*contact_setting.Section{
			"sec_other": {ID: "sec_other", Title: "Should never leak", Enabled: true, Items: []contact_setting.Item{
				{ID: "i1", Type: "info_card", Enabled: true, Fields: map[string]any{"title": "Secret title", "desc": "Secret desc"}},
			}},
		},
	}
	pubTreeWithOther := tree
	sitesCopy := map[string]contact_setting.Layer{"other.test": otherLayer}
	pubTreeWithOther.Sites = sitesCopy
	_, err = model.PublishContactDraft(1, "add other site to storage", "root", &pubTreeWithOther)
	require.NoError(t, err)

	w, body = doJSONReq(r, http.MethodGet, "/api/apiduo/contact", "", map[string]string{"Host": "other.test"})
	assert.Equal(t, http.StatusOK, w.Code)
	data = body["data"].(map[string]any)
	assert.Equal(t, false, data["enabled"], "non-main Host must be gated off in phase 1")
	assert.Equal(t, false, data["rolled_out"])
	assert.Equal(t, "other.test", data["site_key"])
	assert.Empty(t, data["sections"])
	assert.NotContains(t, w.Body.String(), "Secret title")
}

func TestContactPATScopeRulesDeclared(t *testing.T) {
	cases := map[string]string{
		"GET /api/apiduo/admin/contact-setting":           "contact:read",
		"GET /api/apiduo/admin/contact-setting/health":    "contact:read",
		"GET /api/apiduo/admin/contact-setting/guide":     "contact:read",
		"GET /api/apiduo/admin/contact-setting/releases":  "contact:read",
		"POST /api/apiduo/admin/contact-setting/preview":  "contact:read",
		"GET /api/apiduo/admin/contact-inquiries":         "contact:read",
		"PUT /api/apiduo/admin/contact-setting/draft":     "contact:write",
		"POST /api/apiduo/admin/contact-setting/publish":  "contact:write",
		"POST /api/apiduo/admin/contact-setting/rollback": "contact:write",
		"PATCH /api/apiduo/admin/contact-inquiries/:id":   "contact:write",
	}
	for key, wantScope := range cases {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "missing PAT route rule: %s", key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, wantScope, rule.Scope(), key)
	}

	// service 资源目录里必须存在 contact 资源（这样前端创建 PAT 的权限矩阵里能勾选 contact:read / write）
	found := false
	for _, res := range service.AccessTokenScopeDictionary() {
		if res.Resource == "contact" {
			found = true
			assert.Len(t, res.Actions, 2)
		}
	}
	assert.True(t, found, "contact resource must be registered in AccessTokenScopeDictionary")
}

func TestPublicInquiryValidationIdempotencyAndPlaintextKeyBlock(t *testing.T) {
	r, _ := setupContactHTTPTest(t)
	common.ResetBrandSitesForTest()

	tree := contact_setting.DefaultTree()
	tree.Global.Fields["enabled"] = true
	_, err := model.PublishContactDraft(0, "open form", "root", &tree)
	require.NoError(t, err)

	// 1. 空字段拒绝
	w, _ := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", `{"client_token":"tok-12345678","contact_name":"","contact_way":"a@b.com","description":"hi"}`, map[string]string{"Host": "localhost:3000"})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 2. 含明文 Key 拒绝（保护客户防误粘贴）
	w, body := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", `{"client_token":"tok-12345679","contact_name":"Li","contact_way":"li@example.com","description":"my key sk-1234567890abcdefghijklmn is not working"}`, map[string]string{"Host": "localhost:3000"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "PLAINTEXT_KEY_DETECTED", body["code"])

	// 3. 正常提交 + 相同 client_token 重试幂等
	payload := `{"client_token":"tok-idempotent-0001","inquiry_type":"business","company":"ACME","contact_name":"Li","contact_way":"li@example.com","scale":"5k","description":"Need enterprise API access"}`
	w1, b1 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", payload, map[string]string{"Host": "localhost:3000"})
	assert.Equal(t, http.StatusOK, w1.Code, fmt.Sprint(b1))
	w2, b2 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", payload, map[string]string{"Host": "localhost:3000"})
	assert.Equal(t, http.StatusOK, w2.Code)
	d1 := b1["data"].(map[string]any)
	d2 := b2["data"].(map[string]any)
	assert.Equal(t, false, d1["duplicated"])
	assert.Equal(t, true, d2["duplicated"])
	assert.Equal(t, d1["ticket_no"], d2["ticket_no"])
}

func TestContactDraftConcurrentBaselineConflictReturnsClean409(t *testing.T) {
	r, _ := setupContactHTTPTest(t)

	// 1. Save initial draft A with no baseline lock (first write)
	draftA := contact_setting.DefaultTree()
	draftA.Global.Fields["title"] = "Draft A title"
	bA, _ := json.Marshal(draftA)
	w1, _ := doJSONReq(r, http.MethodPut, "/api/apiduo/admin/contact-setting/draft", `{"expected_published_revision":0,"draft":`+string(bA)+`,"base_draft_json":""}`, nil)
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())

	// 2. Another admin submits draft B based on a stale draft baseline -> 409 DRAFT_CONFLICT with no fake revision and A stays intact
	draftB := contact_setting.DefaultTree()
	draftB.Global.Fields["title"] = "Draft B title"
	bB, _ := json.Marshal(draftB)
	w2, body2 := doJSONReq(r, http.MethodPut, "/api/apiduo/admin/contact-setting/draft", `{"expected_published_revision":0,"draft":`+string(bB)+`,"base_draft_json":"{\"global\":{\"fields\":{}}}"}`, nil)
	require.Equal(t, http.StatusConflict, w2.Code, w2.Body.String())
	assert.Equal(t, "DRAFT_CONFLICT", body2["code"])

	// 3. Confirm server draft still holds Draft A
	assert.Equal(t, "Draft A title", model.GetDraftContactTree().Global.Fields["title"])
}
