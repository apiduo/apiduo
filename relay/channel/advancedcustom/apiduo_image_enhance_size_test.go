package advancedcustom

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hostcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/imageusage"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// 客户要 8K、基座只出 4K：入站按 max_output 放行，发基座前截到 base_max_size。
// 倍率不在这里算 —— 步骤的 target 是 8K，`Prepare` 拿实际产物 4K 推出 2x。
func TestCanonicalAllowsRequestedSizeAboveBaseWhenEnhanceCoversIt(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x8192"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.outputLimit = 8192
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v, want the 8K request to be accepted", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "4096x4096" {
		t.Fatalf("size = %q, want the base limit 4096x4096", got)
	}
}

// 没开编排时 8K 仍要 400：再往上没有档位可给，静默截断等于骗客户。
func TestCanonicalRejectsSizeAboveBaseWithoutEnhance(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x8192"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	if err := canonical.normalize(); err == nil {
		t.Fatal("normalize() = nil, want a rejection for 8K without pipeline enhancement")
	}
}

// 截断按原比例缩另一条边，不能把 16:8 截成正方形。
func TestClampToBaseKeepsAspectRatio(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x4096"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.outputLimit = 8192
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "4096x2048" {
		t.Fatalf("size = %q, want 4096x2048", got)
	}
}

// 请求本来就不超过基座时不动它：多一次改写就多一次语义漂移。
func TestClampToBaseLeavesFittingSize(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"2048x1536"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "2048x1536" {
		t.Fatalf("size = %q, want the client value untouched", got)
	}
}

// 无真实 usage 时，8K 便利写法不能落成 1K 的未知尺寸估算；超过上限也不能按原尺寸计量。
func TestPrepareEnhanceEstimateUsesEffectiveTarget(t *testing.T) {
	for _, size := range []string{"8K", "16384x16384"} {
		t.Run(size, func(t *testing.T) {
			raw := fmt.Sprintf(`{"model":"gpt-image-2","prompt":"p","size":%q}`, size)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(raw))
			existing, ok := imageusage.ForRequest("gpt-image-2", "p", size, "", 1, 0)
			require.True(t, ok)
			info := &relaycommon.RelayInfo{
				RelayMode:           relayconstant.RelayModeImagesGenerations,
				EstimatedImageUsage: existing.Usage(),
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gpt-image-2",
					ChannelOtherSettings: dto.ChannelOtherSettings{ImageProtocol: &dto.ImageProtocolConfig{
						Enabled: true, Upstream: dto.ImageUpstreamARK,
						Enhance: &dto.ImageEnhanceConfig{Enabled: true, MaxOutput: 8192, BaseMaxSize: 4096, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}},
					}},
				},
			}
			adaptor := &Adaptor{}
			_, handled, err := adaptor.prepareImageProtocol(c, info)
			require.True(t, handled)
			require.NoError(t, err)
			assert.Equal(t, 12544, info.EstimatedImageUsage.CompletionTokenDetails.ImageTokens)
			assert.Equal(t, "8192x8192", adaptor.imageTargetSize)
		})
	}
}

func TestPrepareEnhanceSizePolicy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		size       string
		ratio      string
		cap        int
		pixels     int64
		wantTarget string
		wantBase   string
		wantError  string
		noSteps    bool
	}{
		{name: "8K square", size: "8K", cap: 8192, wantTarget: "8192x8192", wantBase: "4096x4096"},
		{name: "8K landscape", size: " 8k ", ratio: "5:4", cap: 8192, wantTarget: "8192x6554", wantBase: "4096x3277"},
		{name: "8K portrait", size: "8K", ratio: "4:5", cap: 8192, wantTarget: "6554x8192", wantBase: "3277x4096"},
		{name: "8K not covered", size: "8K", cap: 4096, wantError: "8K"},
		{name: "8K without policy", size: "8K", wantError: "8K"},
		{name: "8K without an executable pipeline", size: "8K", cap: 8192, noSteps: true, wantError: "8K"},
		{name: "4K tier checked by area", size: "4K", cap: 8192, pixels: 16000000, wantError: "max_output_pixels"},
		{name: "portrait tier must honor edge cap", size: "4K", ratio: "9:16", cap: 4096, wantTarget: "2286x4096", wantBase: "2286x4096"},
		{name: "numeric cap applied before base call", size: "16384x8192", cap: 8192, wantTarget: "8192x4096", wantBase: "4096x2048"},
		{name: "area ceiling rejects square", size: "12000x12000", cap: 12000, pixels: 100000000, wantError: "max_output_pixels"},
		{name: "area only policy accepted", size: "10000x6000", pixels: 100000000, wantTarget: "10000x6000", wantBase: "4096x2458"},
		{name: "same long edge allowed with smaller area", size: "12000x6000", cap: 12000, pixels: 100000000, wantTarget: "12000x6000", wantBase: "4096x2048"},
		{name: "area exactly at boundary", size: "10000x10000", cap: 12000, pixels: 100000000, wantTarget: "10000x10000", wantBase: "4096x4096"},
		{name: "legacy area unspecified unchanged", size: "12000x12000", cap: 12000, wantTarget: "12000x12000", wantBase: "4096x4096"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"model":"image-model","prompt":"p","size":%q}`, tc.size)
			if tc.ratio != "" {
				raw = fmt.Sprintf(`{"model":"image-model","prompt":"p","size":%q,"aspect_ratio":%q}`, tc.size, tc.ratio)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(raw))
			cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}
			baseLimit := 4096
			if tc.cap > 0 {
				baseLimit = min(baseLimit, tc.cap)
			}
			enhanceRaw := fmt.Sprintf(`{"enabled":true,"max_output":%d,"max_output_pixels":%d,"base_max_size":%d,"steps":[{"model":"sr","size":"target"}]}`, tc.cap, tc.pixels, baseLimit)
			require.NoError(t, hostcommon.Unmarshal([]byte(enhanceRaw), &cfg.Enhance))
			if tc.noSteps {
				cfg.Enhance.Steps = nil
			}
			info := &relaycommon.RelayInfo{
				RelayMode: relayconstant.RelayModeImagesGenerations,
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName:    "image-model",
					ChannelOtherSettings: dto.ChannelOtherSettings{ImageProtocol: cfg},
				},
			}
			adaptor := &Adaptor{}
			plan, handled, err := adaptor.prepareImageProtocol(c, info)
			require.True(t, handled)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				assert.Nil(t, plan, "invalid policy input must fail before a base request is built")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, plan)
			var body map[string]any
			require.NoError(t, hostcommon.Unmarshal(plan.Body, &body))
			assert.Equal(t, tc.wantBase, body["size"])
			assert.Equal(t, tc.wantTarget, adaptor.imageTargetSize)
		})
	}
}
