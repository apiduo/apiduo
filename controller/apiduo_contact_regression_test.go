// APIDUO:contact-support: regression tests for webhook published-source-of-truth and idempotent retry under rate limit.
package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/contact_setting"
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
