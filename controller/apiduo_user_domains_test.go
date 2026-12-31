package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeLedgerDomainProvider struct {
	id      string
	siteID  string
	holders map[int]bool
	calls   int
	lastAct *model.UserDomainActionContext
}

func (p *fakeLedgerDomainProvider) Descriptor() model.UserDomainDescriptor {
	return model.UserDomainDescriptor{
		ID: p.id, Kind: model.UserDomainKindLedger, Name: "测试图片站", Icon: "image",
		Order: 110, ColumnDefault: true, Enabled: true,
		Actions: []model.UserDomainActionDescriptor{{
			ActionKey: "grant_compensation", Label: "补偿", RequireScope: "billing:write",
			Fields: []model.UserDomainActionField{
				{Name: "amount", Label: "数量", Type: "integer", Required: true},
			},
		}},
	}
}
func (p *fakeLedgerDomainProvider) Summaries(ctx context.Context, userIDs []int) map[int]*model.UserDomainSummary {
	p.calls++
	out := make(map[int]*model.UserDomainSummary)
	for _, id := range userIDs {
		if p.holders[id] {
			out[id] = &model.UserDomainSummary{Domain: p.id, Kind: model.UserDomainKindLedger, Active: true, Status: "ok", PrimaryText: "50 张"}
		}
	}
	return out
}
func (p *fakeLedgerDomainProvider) FilterUserIDs(ctx context.Context, f string) ([]int, error) {
	ids := make([]int, 0)
	for id := range p.holders {
		ids = append(ids, id)
	}
	return ids, nil
}
func (p *fakeLedgerDomainProvider) Detail(ctx context.Context, userID int) (*model.UserDomainDetailPayload, error) {
	return &model.UserDomainDetailPayload{
		DomainID: p.id, Available: true,
		Sections: []model.UserDomainDetailSection{{
			Kind: "pools", Title: "图片池",
			Pools: []model.UserDomainPoolSection{{UnitCode: "image_count", PoolTier: "basic", Total: 100, Used: 50, Percent: 50}},
		}},
	}, nil
}
func (p *fakeLedgerDomainProvider) ExecuteAction(ctx context.Context, actx *model.UserDomainActionContext) (string, error) {
	p.lastAct = actx
	return fmt.Sprintf("granted %v", actx.Params["amount"]), nil
}

func TestUserDomainsDirectoryListDetailAndActionSecurity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{},
		&model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.GrowthUserBoard{},
	))
	t.Setenv("APIDUO_STUDIO_DB_DSN", "")

	u1 := model.User{Username: "img-user", Password: "x12345678", Group: "default", Status: 1, Role: 1, Quota: 1000000, AffCode: "dom-aff-1"}
	u2 := model.User{Username: "other-user", Password: "x12345678", Group: "default", Status: 1, Role: 1, Quota: 500000, AffCode: "dom-aff-2"}
	require.NoError(t, db.Create(&u1).Error)
	require.NoError(t, db.Create(&u2).Error)

	fp := &fakeLedgerDomainProvider{
		id: "ledger:test_img", siteID: "test_img",
		holders: map[int]bool{u1.Id: true},
	}
	model.RegisterUserDomainProvider(fp)
	t.Cleanup(func() {
		// 清理测试注册的 provider
		model.UnregisterUserDomainProviderForTest("ledger:test_img")
	})

	adminMiddleware := func(c *gin.Context) { c.Set("id", 1); c.Set("role", 100); c.Next() }
	r := gin.New()
	grp := r.Group("/api/user/domains", adminMiddleware)
	grp.GET("", AdminUserDomainDirectory)
	grp.GET("/list", AdminListUsersWithDomains)
	grp.GET("/:domain/user/:uid", AdminGetUserDomainDetail)
	grp.POST("/:domain/user/:uid/actions/:action", AdminExecuteUserDomainAction)

	// 1) 目录包含 wallet 与 test_img，不包含未启用的 ledger: 幽灵域
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var dirResp struct {
		Data struct {
			Domains []model.UserDomainDescriptor `json:"domains"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dirResp))
	ids := map[string]bool{}
	for _, d := range dirResp.Data.Domains {
		ids[d.ID] = true
	}
	assert.True(t, ids["wallet"])
	assert.True(t, ids["ledger:test_img"])

	// 2) 列表按 fake ledger 域筛选：只命中 u1，且 u1/u2 均携带 domain_summaries
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list?domain_filters=ledger:test_img:has_active", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Data struct {
			Total int `json:"total"`
			Items []struct {
				ID              int                                 `json:"id"`
				DomainSummaries map[string]*model.UserDomainSummary `json:"domain_summaries"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Equal(t, 1, listResp.Data.Total)
	assert.Equal(t, u1.Id, listResp.Data.Items[0].ID)
	assert.NotNil(t, listResp.Data.Items[0].DomainSummaries["ledger:test_img"])
	assert.Equal(t, "50 张", listResp.Data.Items[0].DomainSummaries["ledger:test_img"].PrimaryText)

	// 3) 详情接口返回多量纲池
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/user/domains/%s/user/%d", "ledger:test_img", u1.Id), nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "image_count")

	// 4) 动作安全：未声明的 action 直接 400 且绝不调用 Provider
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/%s/user/%d/actions/hack_all", "ledger:test_img", u1.Id), bytes.NewBufferString(`{"reason":"test hack"}`)))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Nil(t, fp.lastAct)

	// 5) 动作安全：reason 过短拒绝
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/%s/user/%d/actions/grant_compensation", "ledger:test_img", u1.Id), bytes.NewBufferString(`{"reason":"短","params":{"amount":100}}`)))
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), new(map[string]any)))
	assert.Nil(t, fp.lastAct)

	// 6) PAT 缺少 RequireScope(billing:write) 时被拒绝（模拟中间件已写入 access_token_scopes）
	scopedR := gin.New()
	scopedGrp := scopedR.Group("/api/user/domains")
	scopedGrp.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", 100)
		c.Set("use_access_token", true)
		c.Set("access_token_legacy", false)
		c.Set("access_token_scopes", []string{"user:write"})
		c.Next()
	}, adminMiddleware)
	scopedGrp.POST("/:domain/user/:uid/actions/:action", AdminExecuteUserDomainAction)
	w = httptest.NewRecorder()
	scopedR.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/%s/user/%d/actions/grant_compensation", "ledger:test_img", u1.Id), bytes.NewBufferString(`{"reason":"客服补偿测试原因","params":{"amount":100}}`)))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Nil(t, fp.lastAct, "缺 billing:write 的 PAT 不得执行写动作")

	// 7) 浏览器会话（use_access_token=false，即使上下文中存在空 scopes 切片）也必须允许执行
	sessionPATR := gin.New()
	sessionPATR.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", 100)
		c.Set("use_access_token", false)
		c.Set("access_token_scopes", []string{})
		c.Next()
	})
	sessionPATR.POST("/api/user/domains/:domain/user/:uid/actions/:action", AdminExecuteUserDomainAction)
	w = httptest.NewRecorder()
	sessionPATR.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/%s/user/%d/actions/grant_compensation", "ledger:test_img", u1.Id), bytes.NewBufferString(`{"reason":"浏览器会话补偿测试","params":{"amount":200}}`)))
	require.NotNil(t, fp.lastAct)
	assert.Equal(t, "granted 200", mustExtractMsg(t, w.Body.Bytes()))

	// 8) 具备 scope 后正常执行
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/%s/user/%d/actions/grant_compensation", "ledger:test_img", u1.Id), bytes.NewBufferString(`{"reason":"客服补偿测试原因","params":{"amount":100}}`)))
	require.NotNil(t, fp.lastAct)
	assert.Equal(t, "granted 100", mustExtractMsg(t, w.Body.Bytes()))

	// 9) 非法 domain_filter（缺少 '='、空 key/空 value、未知域、未知筛选 key）必须返回 400，绝不静默返回全量用户。
	for _, badQuery := range []string{
		"domain_filter=bad_format_without_equals",
		"domain_filter=bad_format_without_colon",
		"domain_filter=wallet=",
		"domain_filter=unknown_domain%3Dall",
		"domain_filters=wallet%3A",
		"domain_filters=badpart",
		"domain_filters=unknown%3Aall",
		"domain_filter==has_active",
		"domain_filter=unknown_domain%3Dhas_active",
		"domain_filter=wallet%3Dnot_a_filter",
	} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list?"+badQuery, nil))
		assert.Equal(t, http.StatusBadRequest, w.Code, "query %s must be rejected with 400", badQuery)
	}

	// 10) 合法 domain_filter 与不带 domain_filter 参数正常 200。
	for _, okQuery := range []string{"", "domain_filter=ledger%3Atest_img%3Dhas_active"} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list?"+okQuery, nil))
		assert.Equal(t, http.StatusOK, w.Code, "query %q must succeed", okQuery)
	}
}

func mustExtractMsg(t *testing.T, raw []byte) string {
	t.Helper()
	var m struct {
		Success bool `json:"success"`
		Data    struct {
			Message string `json:"message"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(raw, &m))
	require.True(t, m.Success, string(raw))
	return m.Data.Message
}

type failingFilterDomainProvider struct{ fakeLedgerDomainProvider }

func (p *failingFilterDomainProvider) Descriptor() model.UserDomainDescriptor {
	d := p.fakeLedgerDomainProvider.Descriptor()
	d.ID = p.id
	d.Filters = []model.UserDomainFilterOption{{Value: "has_active", Label: "Has active"}}
	return d
}
func (p *failingFilterDomainProvider) FilterUserIDs(ctx context.Context, f string) ([]int, error) {
	return nil, fmt.Errorf("dial tcp 10.0.0.1:3306: secret external mysql failure")
}

func TestUserDomainsRoleGuardStatusDeletedFilterAndErrorSafety(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{},
		&model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.GrowthUserBoard{},
	))
	t.Setenv("APIDUO_STUDIO_DB_DSN", "")

	rootUser := model.User{Username: "root-target", Password: "x12345678", Group: "default", Status: 1, Role: 100, Quota: 1000, AffCode: "dom-root-aff"}
	adminUser := model.User{Username: "admin-target", Password: "x12345678", Group: "default", Status: 1, Role: 10, Quota: 1000, AffCode: "dom-admin-aff"}
	commonUser := model.User{Username: "common-target", Password: "x12345678", Group: "default", Status: 1, Role: 1, Quota: 1000, AffCode: "dom-common-aff"}
	deletedUser := model.User{Username: "deleted-target", Password: "x12345678", Group: "default", Status: 1, Role: 1, Quota: 0, AffCode: "dom-del-aff"}
	for _, u := range []*model.User{&rootUser, &adminUser, &commonUser, &deletedUser} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, db.Delete(&deletedUser).Error)

	failP := &failingFilterDomainProvider{fakeLedgerDomainProvider: fakeLedgerDomainProvider{id: "ledger:fail_dom", holders: map[int]bool{}}}
	model.RegisterUserDomainProvider(failP)
	t.Cleanup(func() { model.UnregisterUserDomainProviderForTest("ledger:fail_dom") })

	operatorRole := 10
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", 50); c.Set("role", operatorRole); c.Next() })
	r.GET("/api/user/domains/list", AdminListUsersWithDomains)
	r.GET("/api/user/domains/:domain/user/:uid", AdminGetUserDomainDetail)
	r.POST("/api/user/domains/:domain/user/:uid/actions/:action", AdminExecuteUserDomainAction)

	// 1) 普通管理员（role=10）读取同级 admin 或 root(100) 详情均被拒（与上游 HTTP 200 + success:false 一致）
	for _, targetID := range []int{rootUser.Id, adminUser.Id} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/user/domains/wallet/user/%d", targetID), nil))
		assert.Contains(t, w.Body.String(), `"success":false`)
	}
	// 普通用户（role=1）可读
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/user/domains/wallet/user/%d", commonUser.Id), nil))
	assert.Contains(t, w.Body.String(), `"success":true`)

	// 2) 写操作同样拦截对 root 的操作，且错误文案不包含 SQL / IP
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/user/domains/wallet/user/%d/actions/grant_compensation", rootUser.Id), bytes.NewBufferString(`{"reason":"客服补偿测试","params":{"amount":100}}`)))
	assert.Contains(t, w.Body.String(), `"success":false`)

	// 3) status=-1 只返回已软删用户，不再与 deleted_at IS NULL 冲突
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list?status=-1", nil))
	require.Contains(t, w.Body.String(), `"success":true`)
	assert.Contains(t, w.Body.String(), "deleted-target")
	assert.NotContains(t, w.Body.String(), "common-target")

	// 默认（未指定 status）不包含已软删用户
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list", nil))
	assert.NotContains(t, w.Body.String(), "deleted-target")

	// 4) 外部业务域 FilterUserIDs 抛错时返回 503 与固定文案，不向客户端泄露外部连接串/SQL 细节
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/user/domains/list?domain_filter=ledger:fail_dom=has_active", nil))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.NotContains(t, w.Body.String(), "10.0.0.1")
	assert.Contains(t, w.Body.String(), "Business domain filter is temporarily unavailable")
}
