package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemapHardeningTextSettlement(t *testing.T) {
	batch, logConsume, timeout := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.StreamingTimeout
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.StreamingTimeout = true, false, 30
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.StreamingTimeout = batch, logConsume, timeout
	})
	for _, tc := range []struct {
		name   string
		stream bool
		fields int
	}{
		{"JSON", false, 1},
		{"JSON over budget", false, 65},
		{"SSE over budget", true, 65},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const usage = `"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}`
			first := `{"id":"old",` + strings.Repeat(`"model":"private",`, tc.fields)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: "+first+`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}]}`+"\n\ndata: "+`{"choices":[],`+usage+"}\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, first+`"choices":[],`+usage+"}")
			}))
			defer upstream.Close()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "public")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{RemapHardening: true})
			c.Set("model_mapping", `{"public":"private"}`)
			request := &dto.GeneralOpenAIRequest{Model: "public", Messages: []dto.Message{{Role: "user", Content: "hello"}}, Stream: &tc.stream}
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, request, nil)
			require.NoError(t, err)
			info.DisablePing = true
			info.PriceData.ModelRatio, info.PriceData.CompletionRatio, info.PriceData.GroupRatioInfo.GroupRatio = 1, 1, 1
			billing := &recordedSettlement{}
			info.Billing = billing
			writer := helper.NewRemapHardeningWriter(c.Writer, func() (string, bool) { return info.OriginModelName, helper.RemapResponseRewrite(c, info) })
			c.Writer = writer
			finishReply := helper.GuardRemapSettlement(c, info, requestplugin.Reply(c, info.RelayFormat, info))
			apiErr := TextHelper(c, info)
			if tc.stream {
				require.True(t, info.StreamStatus.ResponseFailed(), "failure must be visible at settlement")
			}
			finishReply()
			apiErr = helper.PreflightRemapHardening(c, info, apiErr)
			apiErr = RefundFailedRequestBilling(c, info, apiErr)
			assert.Empty(t, rec.Body.String())
			if tc.fields == 1 {
				require.Nil(t, apiErr)
				assert.Equal(t, []int{5}, billing.settled)
				assert.False(t, billing.refunded)
				writer.Finalize()
				assert.JSONEq(t, `{"id":"old","model":"public","choices":[],`+usage+"}", rec.Body.String())
				return
			}
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeResponseTooLarge, apiErr.GetErrorCode())
			assert.Equal(t, "local", service.RelayErrorSource(apiErr))
			assert.Equal(t, "stop", service.DecideRelayRetry(c, apiErr, 2).Action)
			assert.Empty(t, billing.settled)
			assert.True(t, billing.refunded)
			apiErr.SetClientFacing("req_test")
			envelope := gin.H{"error": apiErr.ToOpenAIError()}
			if tc.stream {
				require.True(t, info.StreamStatus.ResponseFailed())
				require.NoError(t, helper.ObjectData(c, envelope))
				helper.Done(c)
			} else {
				c.JSON(apiErr.StatusCode, envelope)
			}
			writer.Finalize()
			assert.Contains(t, rec.Body.String(), "upstream_response_too_large")
			assert.NotContains(t, rec.Body.String(), "private")
			assert.NotContains(t, rec.Body.String(), "old")
			if !tc.stream {
				assert.Equal(t, http.StatusBadGateway, rec.Code)
			}
		})
	}
}
