// APIDUO:contact-support: regression tests for webhook published-source-of-truth and idempotent retry under rate limit.
package controller

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/contact_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type capturingTransport struct {
	mu    sync.Mutex
	calls []string
	bodies []string
}

func (c *capturingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var bodyStr string
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		bodyStr = string(b)
	}
	c.mu.Lock()
	c.calls = append(c.calls, req.URL.String())
	c.bodies = append(c.bodies, bodyStr)
	c.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`)),
		Request:    req,
	}, nil
}

func (c *capturingTransport) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func TestNotifyWeComInquiryUsesPublishedSnapshotNotDraft(t *testing.T) {
	r, _ := setupContactHTTPTest(t)

	// Intercept http.DefaultTransport so outbound WeCom webhook HTTP calls are captured in-memory (never leave host).
	capTr := &capturingTransport{}
	prevTransport := http.DefaultTransport
	http.DefaultTransport = capTr
	t.Cleanup(func() { http.DefaultTransport = prevTransport })

	// 1. Publish WITHOUT webhook, enable form with high rate limit.
	pubTree := contact_setting.DefaultTree()
	pubTree.Global.Fields["enabled"] = true
	pubTree.Global.Fields["inquiries"] = map[string]any{
		"form_enabled": true, "wecom_webhook": "", "ip_rate_limit_per_hr": 100,
	}
	_, err := model.PublishContactDraft(0, "publish without webhook", "root", &pubTree)
	require.NoError(t, err)

	// 2. Save DRAFT WITH a webhook URL — NOT published yet.
	draftOnly := pubTree
	draftOnly.Global = pubTree.Global
	draftFields := map[string]any{
		"enabled": true, "inquiries": map[string]any{
			"form_enabled": true, "wecom_webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=DRAFT_ONLY_KEY", "ip_rate_limit_per_hr": 100,
		},
	}
	draftOnly.Global.Fields = draftFields
	_, err = model.SaveContactDraft(draftOnly)
	require.NoError(t, err)

	// 3. Submit inquiry via public HTTP endpoint.
	w, body := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries",
		`{"client_token":"webhook-draft-check-01","contact_name":"Li","contact_way":"li@example.com","description":"draft webhook test"}`,
		map[string]string{"Host": "localhost:3000"})
	require.Equal(t, http.StatusOK, w.Code, fmt.Sprint(body))

	// Allow background goroutine to finish (it would return immediately on empty published hook).
	assert.Never(t, func() bool { return capTr.count() > 0 }, 400*time.Millisecond, 50*time.Millisecond, "draft-only webhook must NOT trigger any outbound WeCom HTTP request")

	// 4. Now publish WITH webhook -> next inquiry SHOULD push to published webhook.
	pubTree.Global.Fields = draftFields
	_, err = model.PublishContactDraft(1, "publish with webhook", "root", &pubTree)
	require.NoError(t, err)

	w2, body2 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries",
		`{"client_token":"webhook-pub-check-02","contact_name":"Li","contact_way":"li@example.com","description":"published webhook test"}`,
		map[string]string{"Host": "localhost:3000"})
	require.Equal(t, http.StatusOK, w2.Code, fmt.Sprint(body2))
	assert.Eventually(t, func() bool { return capTr.count() == 1 }, 2*time.Second, 50*time.Millisecond, "published webhook must trigger outbound notification")
	assert.Contains(t, capTr.calls[0], "qyapi.weixin.qq.com")
}

func TestInquiryIdempotentRetryBypassesHourlyIPRateLimit(t *testing.T) {
	r, _ := setupContactHTTPTest(t)

	tree := contact_setting.DefaultTree()
	tree.Global.Fields["enabled"] = true
	tree.Global.Fields["inquiries"] = map[string]any{
		"form_enabled": true, "wecom_webhook": "", "ip_rate_limit_per_hr": 1, // limit = 1 inquiry per IP per hour
	}
	_, err := model.PublishContactDraft(0, "limit 1/hr", "root", &tree)
	require.NoError(t, err)

	first := `{"client_token":"retry-under-limit-01","contact_name":"Li","contact_way":"li@example.com","description":"first accepted"}`
	w1, b1 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", first, map[string]string{"Host": "localhost:3000"})
	require.Equal(t, http.StatusOK, w1.Code)
	ticket1 := b1["data"].(map[string]any)["ticket_no"]

	// New inquiry with different client_token exceeds limit=1 -> 429 INQUIRY_RATE_LIMITED
	w2, b2 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries",
		`{"client_token":"retry-under-limit-02","contact_name":"Li","contact_way":"li@example.com","description":"second new"}`, map[string]string{"Host": "localhost:3000"})
	assert.Equal(t, http.StatusTooManyRequests, w2.Code)
	assert.Equal(t, "INQUIRY_RATE_LIMITED", b2["code"])

	// Retry of ALREADY accepted client_token must return 200 + original ticket (not 429), and not create a 2nd row.
	w3, b3 := doJSONReq(r, http.MethodPost, "/api/apiduo/contact-inquiries", first, map[string]string{"Host": "localhost:3000"})
	require.Equal(t, http.StatusOK, w3.Code, w3.Body.String())
	d3 := b3["data"].(map[string]any)
	assert.Equal(t, ticket1, d3["ticket_no"])
	assert.Equal(t, true, d3["duplicated"])

	var cnt int64
	require.NoError(t, model.DB.Model(&model.BizInquiry{}).Count(&cnt).Error)
	assert.Equal(t, int64(1), cnt)
}

// TestGetContactHealthCountsResolvedSiteOverridesAndTempCodes 回归：
// 健康检查原只扫描 draft.Profiles，导致管理员写在 sites.main 覆盖层里的活码显示 0、7 天短效码也不告警。
// 修复后按主站三层合并后的最终生效分组统计启用中的群码（被覆盖的旧模板码不重复计数）。
func TestGetContactHealthCountsResolvedSiteOverridesAndTempCodes(t *testing.T) {
	_, _ = setupContactHTTPTest(t)

	draft := contact_setting.DefaultTree()
	draft.Global.Fields["enabled"] = true
	// 在站点覆盖层放置 2 个活码（其中 1 个禁用，不应计入）+ 1 个 temp7d 短效码（应触发 warn）
	sm := draft.Sites[contact_setting.MainSiteKey]
	if sm.Sections == nil {
		sm.Sections = map[string]*contact_setting.Section{}
	}
	sm.Sections["sec_site_groups"] = &contact_setting.Section{
		ID: "sec_site_groups", Title: "站点群码", Layout: "cards", Cols: 2, Enabled: true,
		Items: []contact_setting.Item{
			{ID: "g_live_1", Type: "wecom_group", Enabled: true, Fields: map[string]any{"name": "群1", "qr_type": "livecode", "qr_url": "https://apiduo.cn/qr1.png"}},
			{ID: "g_live_disabled", Type: "wecom_group", Enabled: false, Fields: map[string]any{"name": "禁用群", "qr_type": "livecode", "qr_url": "https://apiduo.cn/qr2.png"}},
			{ID: "g_temp_1", Type: "wecom_group", Enabled: true, Fields: map[string]any{"name": "7天群", "qr_type": "temp7d", "qr_url": "https://apiduo.cn/qr3.png"}},
		},
	}
	sm.Order = []string{"sec_site_groups"}
	draft.Sites[contact_setting.MainSiteKey] = sm
	// 站点覆盖 sec_support_main 后，模板层原有的默认分组不应再计入
	_, err := model.SaveContactDraft(draft)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/apiduo/admin/contact-setting/health", nil)
	GetContactHealth(c)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	data := resp["data"].(map[string]any)
	checks := data["checks"].([]any)
	var qrCheck map[string]any
	for _, raw := range checks {
		m := raw.(map[string]any)
		if m["name"] == "WeCom group QR codes" {
			qrCheck = m
			break
		}
	}
	require.NotNil(t, qrCheck, "expected WeCom group QR codes check in health response")
	assert.Equal(t, "warn", qrCheck["status"], "temp7d code present should warn")
	detail := fmt.Sprint(qrCheck["detail"])
	assert.Contains(t, detail, "1 live-code items", "site override live code counted once, disabled live code excluded")
	assert.Contains(t, detail, "1 standard 7-day codes")
}
