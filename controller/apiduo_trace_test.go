package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/trace"

	"github.com/gin-gonic/gin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 这条接口把「控制台地址 + 项目 id」交给管理员，拿到它就能顺着 trace id 读到
// 完整对话 —— 比「能读日志」更强的权限。所以它必须自己判一次：root 或名单内的人，
// 其余一律 403，而且**密钥永远不出现在响应里**。
func TestGetApiduoTraceConfigAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restore := snapshotTraceSettings()
	t.Cleanup(restore)

	call := func(role, userID int) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/apiduo/trace/config", nil)
		c.Set("role", role)
		c.Set("id", userID)
		GetApiduoTraceConfig(c)

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
		}
		return rec.Code, body
	}

	// 普通管理员、不在名单里 → 403
	status, body := call(common.RoleAdminUser, 7)
	if status != http.StatusForbidden || body["success"] != false {
		t.Fatalf("admin without grant = %d %v, want 403", status, body)
	}

	// 把 7 号加进名单 → 200
	applyTraceViewers([]int{7})
	if status, body = call(common.RoleAdminUser, 7); status != http.StatusOK || body["success"] != true {
		t.Fatalf("listed admin = %d %v, want 200", status, body)
	}

	// root 永远可见，不需要名单
	applyTraceViewers(nil)
	if status, body = call(common.RoleRootUser, 99); status != http.StatusOK || body["success"] != true {
		t.Fatalf("root = %d %v, want 200", status, body)
	}

	// 响应里只能有拼链接需要的东西：密钥不能出现。
	data, _ := body["data"].(map[string]any)
	raw, _ := json.Marshal(data)
	if secret := trace.CurrentConfig().SecretKey; secret != "" && strings.Contains(string(raw), secret) {
		t.Fatalf("response leaked the secret key: %s", raw)
	}
	if strings.Contains(strings.ToLower(string(raw)), "secret") {
		t.Fatalf("response carries a secret-shaped field: %s", raw)
	}
}

// 面板「当前生效」要显示运行值，接口就必须把 body 窗口与质量参数一并交出；
// 少一个字段，界面就有一格只能显示占位符 —— 而且没人会发现。
func TestGetApiduoTraceConfigReturnsBodyAndQuality(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restore := snapshotTraceSettings()
	t.Cleanup(restore)

	trace.ApplySettings(trace.Settings{
		Defaults:    trace.Rates{Metadata: 10, Content: 50},
		ParentBased: true,
		Body:        &trace.BodySettings{Mode: trace.BodyHeadTail, HeadBytes: 32768, TailBytes: 16384},
		Quality:     &trace.QualitySettings{ErrorSampleRate: 100, Redact: true, Environment: "staging"},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/apiduo/trace/config", nil)
	c.Set("role", common.RoleRootUser)
	c.Set("id", 99)
	GetApiduoTraceConfig(c)

	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	data := body.Data

	want := map[string]any{
		"body_mode":         "headtail",
		"body_head_bytes":   float64(32768),
		"body_tail_bytes":   float64(16384),
		"error_sample_rate": float64(100),
		"redact":            true,
		"environment":       "staging",
	}
	for key, expect := range want {
		got, ok := data[key]
		if !ok {
			t.Fatalf("response missing %q: %v", key, data)
		}
		if got != expect {
			t.Fatalf("%s = %v, want %v", key, got, expect)
		}
	}
}

func applyTraceViewers(ids []int) {
	conf := trace.CurrentConfig()
	defaults := trace.Rates{}
	policy := conf.Policy
	if policy != nil {
		defaults = policy.Defaults
	}
	settings := trace.Settings{
		Defaults:      defaults,
		Location:      conf.Location,
		ParentBased:   conf.ParentBased,
		ViewerUserIDs: ids,
	}
	if policy != nil {
		settings.Rules = policy.Rules
	}
	trace.ApplySettings(settings)
}

func snapshotTraceSettings() func() {
	conf := trace.CurrentConfig()
	policy := conf.Policy
	defaults := trace.Rates{}
	var rules []trace.Rule
	if policy != nil {
		defaults = policy.Defaults
		rules = policy.Rules
	}
	location := conf.Location
	if location == nil {
		location = time.UTC
	}
	return func() {
		trace.ApplySettings(trace.Settings{
			Defaults:      defaults,
			Rules:         rules,
			Location:      location,
			ParentBased:   conf.ParentBased,
			ViewerUserIDs: conf.TraceViewerUserIDs,
		})
	}
}

func TestTraceDetailRejectsMalformedRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet,
		"/api/apiduo/trace/detail/6c65e85975171df231e8bcc957efae7d?request_id="+"bad%20id", nil)
	c.Params = gin.Params{{Key: "trace_id", Value: "6c65e85975171df231e8bcc957efae7d"}}
	c.Set("role", common.RoleRootUser)
	c.Set("id", 99)
	GetApiduoTraceDetail(c)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
}

func TestIsRequestIDAcceptsGatewayShape(t *testing.T) {
	for _, ok := range []string{"202612281324594291875838268d9d6X5C1tsw0", "req-1", "a.b_c:d"} {
		if !isRequestID(ok) {
			t.Fatalf("isRequestID(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", strings.Repeat("a", 129), "has space", "semi;colon"} {
		if isRequestID(bad) {
			t.Fatalf("isRequestID(%q) = true", bad)
		}
	}
}

func TestApiduoTraceDetailGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(snapshotTraceSettings())
	applyTraceViewers(nil)
	const validID = "6c65e85975171df231e8bcc957efae7d"
	for _, route := range []struct {
		suffix  string
		handler gin.HandlerFunc
	}{
		{"meta", GetApiduoTraceMeta},
		{"io", GetApiduoTraceIO},
	} {
		t.Run(route.suffix, func(t *testing.T) {
			for _, tc := range []struct {
				role               int
				traceID, requestID string
				status             int
			}{
				{common.RoleRootUser, "bad", "req", http.StatusBadRequest},
				{common.RoleRootUser, validID, "bad%20id", http.StatusBadRequest},
				{common.RoleAdminUser, validID, "req", http.StatusForbidden},
			} {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/apiduo/trace/detail/"+tc.traceID+"/"+route.suffix+"?request_id="+tc.requestID, nil)
				c.Params = gin.Params{{Key: "trace_id", Value: tc.traceID}}
				c.Set("role", tc.role)
				c.Set("id", 7)
				route.handler(c)
				require.Equal(t, tc.status, rec.Code)
				var body map[string]any
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, false, body["success"])
			}
		})
	}
}
