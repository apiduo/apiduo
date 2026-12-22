package controller

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	// APIDUO:ws-test:BEGIN
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	// APIDUO:ws-test:END
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func isolatedWebSockets(t *testing.T) {
	t.Helper()
	original := wsmanager.Gateway
	wsmanager.Gateway = wsmanager.NewSessionGroup()
	t.Cleanup(func() { wsmanager.Gateway = original })
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
	disableWebSocketPerfMetrics(t)
}

// Realtime 请求会写入进程级性能桶，测试关闭采样，避免污染后续模型广场用例。
func disableWebSocketPerfMetrics(t *testing.T) {
	t.Helper()
	const option = "perf_metrics_setting.enabled"
	previous := config.GlobalConfig.ExportAllConfigs()[option]
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{option: previous}))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{option: "false"}))
}

func TestWebSocketShutdownRealtimeAccounting(t *testing.T) {
	runRealtimeAccounting(t, "normal")
}

func TestWebSocketRealtimeBillingFailures(t *testing.T) {
	for _, mode := range []string{"first-low", "second-low", "read-user", "read-token", "partial", "lost-wallet-ack", "final-failure", "disabled", "disabled-partial"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, mode) })
	}
}

func TestWebSocketRealtimeInterruptedText(t *testing.T) {
	for _, mode := range []string{"response.text.delta", "response.output_text.delta", "mixed", "authoritative"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, mode) })
	}
}

func TestWebSocketRealtimeZeroQuota(t *testing.T) {
	for _, mode := range []string{"zero", "disabled-zero", "round-zero", "disabled-round-zero", "free", "disabled-free"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, mode) })
	}
}

func TestWebSocketRealtimeParallelResponses(t *testing.T) {
	for _, mode := range []string{"parallel-interrupted", "parallel-fallback", "parallel-ambiguous"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, mode) })
	}
}

func TestWebSocketRealtimeInstructions(t *testing.T) {
	for _, mode := range []string{"parallel-default-instructions", "parallel-mixed-instructions", "parallel-override-instructions", "parallel-empty-instructions", "parallel-prompt-instructions"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, mode) })
	}
}

func TestWebSocketRealtimeParallelMetadata(t *testing.T) {
	for _, mode := range []string{"reversed", "zero", "authoritative", "missing", "late-match", "unresolved", "created-only", "chain", "equivalent", "one-sided", "equivalent-close"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, "parallel-meta-"+mode+"-instructions") })
	}
}

func TestWebSocketRealtimeAuthoritativeZero(t *testing.T) {
	for _, mode := range []string{"failed", "override-failed", "after-success", "missing-empty", "missing-delivered", "missing-unmeasured", "empty-object"} {
		t.Run(mode, func(t *testing.T) { runRealtimeAccounting(t, "parallel-explicit-"+mode+"-instructions") })
	}
}

func runRealtimeAccounting(t *testing.T, mode string) {
	isolatedWebSockets(t)
	user, token := setupResponsesWSRequestTest(t)
	oldBatch, oldLogs := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, true
	oldModels, oldGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"rt-billing":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLogs
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModels))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
	})
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Log{}))
	ch := model.Channel{Name: "realtime", Type: constant.ChannelTypeOpenAI}
	require.NoError(t, model.DB.Create(&ch).Error)
	t.Cleanup(func() {
		require.NoError(t, model.LOG_DB.Where("user_id = ? AND channel_id = ?", user.Id, ch.Id).Delete(&model.Log{}).Error)
		require.NoError(t, model.DB.Delete(&ch).Error)
	})
	require.NoError(t, model.DB.Model(user).Update("quota", 10000000).Error)
	common.LogConsumeEnabled = !strings.HasPrefix(mode, "disabled")
	estimate := strings.HasPrefix(mode, "response.") || mode == "mixed"
	zero := strings.HasSuffix(mode, "zero") || strings.HasSuffix(mode, "free")
	modelRatio := 1.0
	prepay := 5
	if zero {
		prepay = 0
		modelRatio = 0
		if strings.HasSuffix(mode, "round-zero") {
			modelRatio = 0.001
		}
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{"rt-billing":%g}`, modelRatio)))
	}
	startBalance := 100
	configured := strings.HasSuffix(mode, "-instructions")
	if configured {
		startBalance = 1000
	}
	switch mode {
	case "first-low", "final-failure":
		startBalance = 10
	case "second-low":
		startBalance = 20
	}
	require.NoError(t, model.DB.Model(token).Update("remain_quota", startBalance).Error)
	var armed, fired atomic.Bool
	if mode == "read-user" || mode == "read-token" {
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("fail_read", func(tx *gorm.DB) {
			if armed.Load() && (mode == "read-user" && tx.Statement.Table == "users" || mode == "read-token" && tx.Statement.Table == "tokens") && fired.CompareAndSwap(false, true) {
				tx.AddError(context.DeadlineExceeded)
			}
		}))
	}
	partial := strings.HasSuffix(mode, "partial")
	if partial || mode == "final-failure" || mode == "lost-wallet-ack" {
		fail := func(tx *gorm.DB) {
			if armed.Load() && (partial && tx.Statement.Table == "tokens" || !partial && tx.Statement.Table == "users") && fired.CompareAndSwap(false, true) {
				tx.AddError(context.DeadlineExceeded)
			}
		}
		if mode == "lost-wallet-ack" {
			require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("lost_ack", fail))
		} else {
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("fail_update", fail))
		}
	}
	ordinary := mode == "normal" || mode == "disabled" || zero || mode == "authoritative"
	responses := 1
	if ordinary || mode == "second-low" {
		responses = 2
	}
	parallel := strings.HasPrefix(mode, "parallel-")
	ambiguous := mode == "parallel-ambiguous" || mode == "parallel-explicit-missing-unmeasured-instructions"
	frames := []string{
		`{"type":"response.created","response":{"id":"A","conversation_id":"chat"}}`,
		`{"type":"response.created","response":{"id":"B","conversation_id":null}}`,
		`{"type":"response.output_text.delta","response_id":"B","delta":"delivered B text"}`,
	}
	switch mode {
	case "parallel-interrupted":
		frames = append(frames, `{"type":"response.done","response":{"id":"A","usage":{"total_tokens":10,"input_tokens":10,"input_token_details":{"text_tokens":10}}}}`)
	case "parallel-fallback":
		frames = append(frames, `{"type":"response.text.delta","response":{"id":"A"},"delta":"delivered A text"}`, `{"type":"response.done","response_id":"A"}`, `{"type":"response.done","response":{"id":"B","usage":{"total_tokens":10,"input_tokens":10,"input_token_details":{"text_tokens":10}}}}`)
	case "parallel-ambiguous":
		frames = append(frames, `{"type":"response.text.delta","delta":"unknown owner"}`)
	}
	// APIDUO:realtime-input-test:BEGIN
	var clientFrames []string
	var thirdRequest string
	wantInput, wantOutput := 120, 20
	if configured {
		clientFrames = []string{`{"type":"session.update","session":{"instructions":"use the default voice and speak with care"}}`}
		outside := `{"type":"response.create","response":{"conversation":"none"}}`
		frames = []string{`{"type":"response.created","response":{"id":"B","conversation_id":null}}`}
		if mode == "parallel-mixed-instructions" {
			clientFrames = append(clientFrames, fmt.Sprintf(`{"type":"input_audio_buffer.append","audio":"%s"}`, base64.StdEncoding.EncodeToString(make([]byte, 960))), `{"type":"response.create","response":{}}`)
			frames = append(frames, `{"type":"response.created","response":{"id":"A","conversation_id":"chat"}}`, `{"type":"response.done","response":{"id":"A","usage":{"total_tokens":10,"input_tokens":10,"input_token_details":{"text_tokens":10}}}}`)
			wantInput += 10
		}
		if mode == "parallel-override-instructions" || mode == "parallel-empty-instructions" {
			override := "respond briefly"
			if mode == "parallel-empty-instructions" {
				override = ""
			}
			outside = fmt.Sprintf(`{"type":"response.create","response":{"conversation":"none","instructions":%q}}`, override)
			frames = append(frames, `{"type":"response.text.delta","response_id":"B","delta":"delivered"}`, `{"type":"response.done","response":{"id":"B"}}`)
			wantInput = tokenkit.Count("rt-billing", override)
			wantOutput = tokenkit.Count("rt-billing", "delivered")
		} else {
			frames = append(frames, `{"type":"response.done","response":{"id":"B","usage":{"total_tokens":140,"input_tokens":120,"output_tokens":20,"input_token_details":{"text_tokens":120},"output_token_details":{"text_tokens":20}}}}`)
		}
		if mode == "parallel-prompt-instructions" {
			clientFrames = append(clientFrames, `{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello there"}]}}`)
			outside = `{"type":"response.create","response":{}}`
			frames = []string{
				`{"type":"response.created","response":{"id":"C","conversation_id":"chat"}}`,
				`{"type":"response.output_text.delta","response_id":"C","delta":"delivered"}`,
				`{"type":"response.done","response":{"id":"C"}}`,
			}
			wantInput = tokenkit.Count("rt-billing", "use the default voice and speak with care") + tokenkit.Count("rt-billing", "hello there")
			wantOutput = tokenkit.Count("rt-billing", "delivered")
		}
		if strings.HasPrefix(mode, "parallel-explicit-") {
			frames = frames[:1]
			wantInput, wantOutput = 0, 0
			if mode == "parallel-explicit-override-failed-instructions" {
				outside = `{"type":"response.create","response":{"conversation":"none","instructions":"speak softly"}}`
			}
			if mode == "parallel-explicit-after-success-instructions" {
				clientFrames = append(clientFrames, outside)
				frames = append([]string{`{"type":"response.done","response":{"id":"A","conversation_id":null,"usage":{"total_tokens":10,"input_tokens":10,"input_token_details":{"text_tokens":10}}}}`}, frames...)
				wantInput = 10
			}
			if mode == "parallel-explicit-missing-unmeasured-instructions" {
				frames = append(frames, `{"type":"response.done","response":{"id":"B","output":[{"type":"message"}]}}`)
			} else if mode == "parallel-explicit-empty-object-instructions" {
				frames = append(frames, `{"type":"response.done","response":{"id":"B","status":"cancelled","usage":{}}}`)
			} else if strings.Contains(mode, "missing-") {
				if strings.Contains(mode, "delivered") {
					frames = append(frames, `{"type":"response.text.delta","response_id":"B","delta":"delivered"}`)
					wantInput = tokenkit.Count("rt-billing", "use the default voice and speak with care")
					wantOutput = tokenkit.Count("rt-billing", "delivered")
				}
				frames = append(frames, `{"type":"response.done","response":{"id":"B"}}`)
			} else {
				frames = append(frames, `{"type":"response.done","response":{"id":"B","status":"failed","output":[],"usage":{"total_tokens":0,"input_tokens":0,"output_tokens":0}}}`)
			}
		}
		clientFrames = append(clientFrames, outside)
		if strings.HasPrefix(mode, "parallel-meta-") {
			const short = "brief"
			const long = "use a significantly more detailed answer with examples"
			clientFrames = []string{
				fmt.Sprintf(`{"type":"response.create","response":{"conversation":"none","instructions":%q,"metadata":{"slot":"A"}}}`, short),
				fmt.Sprintf(`{"type":"response.create","response":{"conversation":"none","instructions":%q,"metadata":{"slot":"B"}}}`, long),
			}
			frames = []string{`{"type":"response.created","response":{"id":"B","conversation_id":null}}`, `{"type":"response.created","response":{"id":"A","conversation_id":null}}`}
			a := `{"type":"response.done","response":{"id":"A","metadata":{"slot":"A"},"usage":{"total_tokens":10,"input_tokens":10,"input_token_details":{"text_tokens":10}}}}`
			b := `{"type":"response.done","response":{"id":"B","metadata":{"slot":"B"},"usage":{"total_tokens":20,"input_tokens":20,"input_token_details":{"text_tokens":20}}}}`
			wantInput, wantOutput = 30, 0
			if mode != "parallel-meta-created-only-instructions" {
				frames = append(frames, `{"type":"response.text.delta","response_id":"B","delta":"delivered"}`)
			}
			switch mode {
			// APIDUO:billing-fix:BEGIN
			case "parallel-meta-chain-instructions":
				const third = "answer in one sentence"
				thirdRequest = fmt.Sprintf(`{"type":"response.create","response":{"conversation":"none","instructions":%q,"metadata":{"slot":"C"}}}`, third)
				frames = append(frames[:2], strings.Replace(b, `"metadata":{"slot":"B"},`, "", 1),
					`{"type":"response.created","response":{"id":"C","conversation_id":null}}`,
					`{"type":"response.text.delta","response_id":"C","delta":"delivered"}`,
					`{"type":"response.done","response":{"id":"C"}}`, a)
				wantInput, wantOutput = 30+tokenkit.Count("rt-billing", third), tokenkit.Count("rt-billing", "delivered")
			case "parallel-meta-equivalent-close-instructions":
				// 等价输入尚未回显 metadata 时正常断连，费用可按等价估算确定。
				clientFrames[0] = strings.Replace(clientFrames[0], short, long, 1)
				wantInput, wantOutput = tokenkit.Count("rt-billing", long), tokenkit.Count("rt-billing", "delivered")
			case "parallel-meta-equivalent-instructions", "parallel-meta-one-sided-instructions":
				clientFrames[0] = strings.Replace(clientFrames[0], short, long, 1)
				if mode == "parallel-meta-one-sided-instructions" {
					clientFrames[0] = strings.Replace(clientFrames[0], `,"metadata":{"slot":"A"}`, "", 1)
					frames[0], frames[1] = frames[1], `{"type":"response.created","response":{"id":"B","conversation_id":null,"metadata":{"slot":"B"}}}`
				}
				frames = append(frames, `{"type":"response.done","response":{"id":"B"}}`, strings.Replace(a, `"metadata":{"slot":"A"},`, "", 1))
				wantInput, wantOutput = 10+tokenkit.Count("rt-billing", long), tokenkit.Count("rt-billing", "delivered")
			// APIDUO:billing-fix:END
			case "parallel-meta-reversed-instructions":
				frames = append(frames, b, a)
			case "parallel-meta-zero-instructions":
				frames = append(frames, `{"type":"response.done","response":{"id":"B","usage":{}}}`, a)
				wantInput = 10
			case "parallel-meta-authoritative-instructions":
				frames = append(frames, strings.ReplaceAll(a, `"metadata":{"slot":"A"},`, ""), strings.ReplaceAll(b, `"metadata":{"slot":"B"},`, ""))
			case "parallel-meta-missing-instructions":
				frames = append(frames, `{"type":"response.done","response":{"id":"B","metadata":{"slot":"B"}}}`, a)
				wantInput, wantOutput = 10+tokenkit.Count("rt-billing", long), tokenkit.Count("rt-billing", "delivered")
			case "parallel-meta-late-match-instructions", "parallel-meta-unresolved-instructions":
				if mode == "parallel-meta-unresolved-instructions" {
					a = strings.ReplaceAll(a, `"metadata":{"slot":"A"},`, "")
				}
				frames = append(frames, `{"type":"response.done","response":{"id":"B"}}`, a)
				wantInput, wantOutput = 10+tokenkit.Count("rt-billing", long), tokenkit.Count("rt-billing", "delivered")
			case "parallel-meta-created-only-instructions":
				wantInput = 0
			}
		}
	}
	// APIDUO:realtime-input-test:END
	upstreamDone := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(upstreamDone)
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		if parallel {
			for _, clientFrame := range clientFrames {
				_, got, err := conn.ReadMessage()
				if !assert.NoError(t, err) || !assert.JSONEq(t, clientFrame, string(got)) {
					return
				}
			}
			for i, frame := range frames {
				if thirdRequest != "" && i == 3 {
					_, got, err := conn.ReadMessage()
					if !assert.NoError(t, err) || !assert.JSONEq(t, thirdRequest, string(got)) {
						return
					}
				}
				if !assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(frame))) {
					return
				}
			}
			_, _, _ = conn.ReadMessage()
			return
		}
		for range responses {
			if estimate || mode == "authoritative" {
				event := "response.output_text.delta"
				if estimate && mode != "mixed" {
					event = mode
				}
				if !assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"%s","delta":"delivered"}`, event)))) {
					return
				}
				if mode == "mixed" {
					data := base64.StdEncoding.EncodeToString(make([]byte, 960))
					if !assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"response.audio.delta","delta":"%s"}`, data)))) {
						return
					}
				}
				if estimate {
					continue
				}
			}
			if !ordinary && !assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.text.delta","delta":"delivered"}`))) {
				return
			}
			if !assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":{"input_tokens":10,"total_tokens":10,"input_token_details":{"text_tokens":10}}}}`))) {
				return
			}
		}
		_, _, _ = conn.ReadMessage()
	}))
	defer upstream.Close()
	engine := gin.New()
	done := make(chan struct{})
	engine.GET("/v1/realtime", func(c *gin.Context) {
		defer close(done)
		c.Set("id", user.Id)
		c.Set(common.RequestIdKey, "rt-shutdown-proof")
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		finish := service.TrackWebSocket(c, conn, wsmanager.KindRealtime)
		if !assert.NotNil(t, finish) {
			return
		}
		defer finish()
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelId, ch.Id)
		common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-change-me")
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "rt-billing")
		info := &relaycommon.RelayInfo{RequestId: "rt-shutdown-proof", UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, OriginModelName: "rt-billing", UserGroup: "default", UsingGroup: "default", ClientWs: conn, RelayFormat: types.RelayFormatOpenAIRealtime, RelayMode: relayconstant.RelayModeRealtime, RequestURLPath: "/v1/realtime", StartTime: time.Now(), ForcePreConsume: true}
		info.PriceData.ModelRatio = modelRatio
		info.UsePrice = strings.HasSuffix(mode, "free")
		info.PriceData.UsePrice = info.UsePrice
		info.PriceData.GroupRatioInfo.GroupRatio = 1
		info.UserSetting.BillingPreference = "wallet_only"
		if !assert.Nil(t, service.PreConsumeBilling(c, prepay, info)) {
			return
		}
		armed.Store(true)
		assert.Nil(t, relay.WssHelper(c, info))
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/realtime", nil)
	require.NoError(t, err)
	defer client.Close()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(6*time.Second)))
	if parallel {
		for _, frame := range clientFrames {
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(frame)))
		}
		for i, frame := range frames {
			if ambiguous && i == len(frames)-1 {
				break
			}
			_, message, err := client.ReadMessage()
			require.NoError(t, err)
			require.JSONEq(t, frame, string(message))
			if thirdRequest != "" && i == 2 {
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(thirdRequest)))
			}
		}
		responses = 0
	}
	for i := range responses {
		if !ordinary || mode == "authoritative" {
			_, msg, err := client.ReadMessage()
			require.NoError(t, err)
			require.Contains(t, string(msg), "delivered")
			if mode == "mixed" {
				_, audio, err := client.ReadMessage()
				require.NoError(t, err)
				require.Contains(t, string(audio), "response.audio.delta")
			}
			if !ordinary && i == responses-1 {
				break
			}
		}
		_, msg, err := client.ReadMessage()
		require.NoError(t, err)
		require.Contains(t, string(msg), "response.done")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, gateway.Config.Shutdown(ctx))
	if ordinary || estimate || parallel && !ambiguous {
		select {
		case <-done:
			t.Fatal("HTTP shutdown unexpectedly waited for hijacked websocket")
		default:
		}
		var before model.User
		require.NoError(t, model.DB.First(&before, user.Id).Error)
		held := 25
		if estimate {
			held = prepay
		}
		if zero {
			held = 0
		}
		if mode == "parallel-interrupted" {
			held = 15
		}
		if mode == "parallel-fallback" {
			held = 15 + tokenkit.Count("rt-billing", "delivered A text")
		}
		// APIDUO:realtime-input-test:BEGIN
		if configured {
			held = prepay + wantInput + wantOutput
			// APIDUO:billing-fix:BEGIN
			if thirdRequest != "" {
				held = prepay + 30
			}
			// APIDUO:billing-fix:END
			if mode == "parallel-meta-late-match-instructions" || mode == "parallel-meta-unresolved-instructions" || mode == "parallel-meta-equivalent-instructions" {
				held = prepay + 10
			}
			if mode == "parallel-meta-equivalent-close-instructions" {
				held = prepay
			}
		}
		// APIDUO:realtime-input-test:END
		require.Equal(t, 10000000-held, before.Quota)
		service.ShutdownWebSockets(ctx)
		_, _, closeErr := client.ReadMessage()
		require.True(t, websocket.IsCloseError(closeErr, websocket.CloseGoingAway), "%v", closeErr)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("realtime handler did not stop")
	}
	select {
	case <-upstreamDone:
	case <-ctx.Done():
		t.Fatal("upstream still connected")
	}
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("request_id = ? AND user_id = ?", "rt-shutdown-proof", user.Id).Find(&logs).Error)
	require.NoError(t, model.DB.First(user, user.Id).Error)
	require.NoError(t, model.DB.First(token, token.Id).Error)
	require.NoError(t, model.DB.First(&ch, ch.Id).Error)
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	if strings.HasPrefix(mode, "read-") || partial || mode == "lost-wallet-ack" || mode == "final-failure" {
		require.True(t, fired.Load())
	}
	if partial || mode == "lost-wallet-ack" || mode == "final-failure" {
		require.Empty(t, logs)
		require.Len(t, files, 1)
		note, err := os.ReadFile(files[0])
		require.NoError(t, err)
		require.Contains(t, string(note), "expected=10")
		require.Contains(t, string(note), fmt.Sprintf("token_id=%d ", token.Id))
		require.Contains(t, string(note), "prepaid=5")
		require.Contains(t, string(note), "input=10")
		if partial {
			require.Contains(t, string(note), "funding=confirmed token=unknown")
		} else {
			require.Contains(t, string(note), "funding=unknown token=not_attempted")
		}
		paid := 15
		if mode == "final-failure" {
			paid = 5
		}
		require.Equal(t, 10000000-paid, user.Quota)
		require.Equal(t, startBalance-5, token.RemainQuota)
		require.Zero(t, user.UsedQuota)
		require.Zero(t, ch.UsedQuota)
		require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
		require.NoError(t, model.StartLogWriter())
		return
	}
	if ambiguous || mode == "parallel-meta-unresolved-instructions" {
		require.Empty(t, logs)
		require.Len(t, files, 1)
		require.Contains(t, assertLiveWSGap(t, "rt-shutdown-proof"), "ambiguous_response")
		resolveSocketGap(t)
		return
	}
	want := responses * 10
	if configured && wantInput+wantOutput == 0 {
		require.Empty(t, logs)
		require.Zero(t, user.RequestCount)
	} else if configured {
		require.Len(t, logs, 1)
		require.Equal(t, wantInput, logs[0].PromptTokens)
		require.Equal(t, wantOutput, logs[0].CompletionTokens)
		want = wantInput + wantOutput
	} else if parallel {
		text := "delivered B text"
		if mode == "parallel-fallback" {
			text = "delivered A text"
		}
		output := tokenkit.Count("rt-billing", text)
		require.Positive(t, output)
		require.Len(t, logs, 1)
		require.Equal(t, output, logs[0].CompletionTokens)
		require.Equal(t, 10, logs[0].PromptTokens)
		want = 10 + output
	}
	if estimate {
		require.Len(t, logs, 1)
		want = logs[0].Quota
		require.Positive(t, want)
		require.Zero(t, logs[0].PromptTokens)
		text := tokenkit.Count("rt-billing", "delivered")
		require.Positive(t, text)
		if mode == "mixed" {
			require.Greater(t, logs[0].CompletionTokens, text)
		} else {
			require.Equal(t, text, logs[0].CompletionTokens)
		}
	} else if zero {
		want = 0
	}
	if common.LogConsumeEnabled && (!configured || wantInput+wantOutput > 0) {
		require.Len(t, logs, 1)
		require.Equal(t, want, logs[0].Quota)
		if !estimate && !parallel {
			require.Equal(t, responses*10, logs[0].PromptTokens)
			require.Zero(t, logs[0].CompletionTokens)
		}
	} else {
		require.Empty(t, logs)
	}
	require.Equal(t, 10000000-want, user.Quota)
	require.Equal(t, startBalance-want, token.RemainQuota)
	require.Equal(t, want, token.UsedQuota)
	require.EqualValues(t, want, user.UsedQuota)
	require.EqualValues(t, want, ch.UsedQuota)
	require.Empty(t, files)
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
}

func TestWebSocketShutdownResponsesAccounting(t *testing.T) {
	isolatedWebSockets(t)
	fixture := newResponsesWSBillingTest(t, `tier("output", c * 2)`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		for _, event := range []string{`{"type":"response.created","response":{"id":"partial","status":"in_progress"}}`, `{"type":"response.output_text.delta","delta":"hello"}`} {
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
				return
			}
		}
		_, _, _ = ws.ReadMessage()
	})
	disableWebSocketPerfMetrics(t)
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi","max_output_tokens":1}`)))
	require.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	require.Equal(t, "response.output_text.delta", readResponsesWSTestEvent(t, fixture.client)["type"])
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service.ShutdownWebSockets(ctx)
	require.NoError(t, ctx.Err())
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1})
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestWebSocketShutdownTimeoutBlocksBilling(t *testing.T) {
	isolatedWebSockets(t)
	closed := make(chan struct{})
	_, session := wsmanager.Gateway.Open(t.Context(), wsmanager.SessionInfo{Kind: wsmanager.KindRealtime, RequestID: "stuck-session"}, func() { close(closed) })
	require.NotNil(t, session)
	session.Charge("", 9, 3, 40)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	service.ShutdownWebSockets(ctx)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("websocket did not receive shutdown")
	}
	_, rejected := wsmanager.Gateway.Open(t.Context(), wsmanager.SessionInfo{Kind: wsmanager.KindResponses}, func() {})
	require.Nil(t, rejected)
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	marker, err := os.ReadFile(files[0])
	require.NoError(t, err)
	for _, field := range []string{"stuck-session", "user_id=9", "quota=40", "channel=3"} {
		require.Contains(t, string(marker), field)
	}
	require.NoError(t, model.StartLogWriter())
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
	_, err = service.RunBillingIssueForPeriod(t.Context(), "2025-11")
	require.ErrorContains(t, err, "gap")
	session.Logged()
	session.Finish(model.RecordWebSocketGap)
	require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
}

func TestWebSocketUnknownChargeSurvivesHandlerExit(t *testing.T) {
	isolatedWebSockets(t)
	_, session := wsmanager.Gateway.Open(t.Context(), wsmanager.SessionInfo{Kind: wsmanager.KindRealtime, RequestID: "unknown-charge"}, func() {})
	require.NotNil(t, session)
	session.Charge("", 9, 3, 12)
	session.Uncertain()
	session.Logged()
	session.Finish(model.RecordWebSocketGap)
	service.ShutdownWebSockets(t.Context())
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, model.StartLogWriter())
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
	require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
	require.NoError(t, model.StartLogWriter())
}

func TestWebSocketResponsesRequestIsolation(t *testing.T) {
	for _, mode := range []string{"funding", "lost-ack", "token", "disabled", "disabled-token"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			var armed, fired atomic.Bool
			var prepaid atomic.Int64
			fixture := newResponsesWSBillingTest(t, `tier("base", p * 2)`, func(ws *websocket.Conn, _ *http.Request) {
				for i := range 2 {
					if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
						return
					}
					if i == 0 {
						var u model.User
						if !assert.NoError(t, model.DB.Where("username = ?", "responses-ws-user").Take(&u).Error) {
							return
						}
						prepaid.Store(int64(100000 - u.Quota))
						armed.Store(true)
					}
					msg := fmt.Sprintf(`{"type":"response.completed","response":{"id":"r%d","status":"completed","model":"ws-billing","output":[],"usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`, i)
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(msg))) {
						return
					}
				}
				_, _, _ = ws.ReadMessage()
			})
			disableWebSocketPerfMetrics(t)
			common.LogConsumeEnabled = !strings.HasPrefix(mode, "disabled")
			tokenFailure := strings.HasSuffix(mode, "token")
			fail := func(tx *gorm.DB) {
				if armed.Load() && (tokenFailure && tx.Statement.Table == "tokens" || !tokenFailure && tx.Statement.Table == "users") && fired.CompareAndSwap(false, true) {
					tx.AddError(context.DeadlineExceeded)
				}
			}
			if mode == "lost-ack" {
				require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("response_failure", fail))
			} else if mode != "disabled" {
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("response_failure", fail))
			}
			for range 2 {
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
				require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
			}
			// 上游连接仍在等待下一笔请求，出账与清理必须已经看到首笔异常。
			if mode != "disabled" {
				assertLiveWSGap(t, "responses-ws-billing-ws-0")
				select {
				case <-fixture.done:
					t.Fatal("socket already closed")
				default:
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			service.ShutdownWebSockets(ctx)
			fixture.closeAndWait(t)
			files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
			require.NoError(t, err)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("type=?", model.LogTypeConsume).Order("id").Find(&logs).Error)
			if mode == "disabled" {
				require.Empty(t, files)
				require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			} else {
				require.True(t, fired.Load())
				require.Len(t, files, 1)
				note, err := os.ReadFile(files[0])
				require.NoError(t, err)
				require.Contains(t, string(note), "responses-ws-billing-ws-0")
				require.Contains(t, string(note), fmt.Sprintf("token_id=%d ", fixture.token.Id))
				require.Contains(t, string(note), fmt.Sprintf("expected=1000 prepaid=%d ", prepaid.Load()))
				require.NotContains(t, string(note), "responses-ws-billing-ws-1")
				if tokenFailure {
					require.Contains(t, string(note), "funding=confirmed token=unknown")
				} else {
					require.Contains(t, string(note), "funding=unknown token=not_attempted")
				}
				require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
				require.NoError(t, model.StartLogWriter())
			}
			wallet, token, stats := 2000, 2000, 2000
			if mode != "disabled" {
				token = 1000 + int(prepaid.Load())
			}
			if !tokenFailure && mode != "disabled" {
				stats = 1000
			}
			if mode == "funding" {
				wallet = 1000 + int(prepaid.Load())
			}
			if common.LogConsumeEnabled {
				require.Len(t, logs, stats/1000)
				require.Equal(t, "responses-ws-billing-ws-1", logs[len(logs)-1].RequestId)
				for _, l := range logs {
					require.Equal(t, 1000, l.Quota)
				}
			} else {
				require.Empty(t, logs)
			}
			require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
			require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
			require.Equal(t, 100000-wallet, fixture.user.Quota)
			require.Equal(t, 3000-token, fixture.token.RemainQuota)
			require.Equal(t, stats, fixture.user.UsedQuota)
		})
	}
}

func TestWebSocketTimeoutKeepsAllRequests(t *testing.T) {
	group := wsmanager.NewSessionGroup()
	_, s := group.Open(t.Context(), wsmanager.SessionInfo{Kind: wsmanager.KindResponses, RequestID: "connection"}, func() {})
	require.NotNil(t, s)
	s.Reserved("first", 9, 10, 0, 5, "wallet")
	s.Result("first", true, context.DeadlineExceeded)
	s.Logged("first")
	s.Reserved("cancel", 9, 10, 0, 5, "wallet")
	s.Refunded("cancel")
	s.Reserved("second", 9, 10, 0, 5, "wallet")
	s.Result("second", true, nil)
	s.Logged("second")
	s.Reserved("third", 9, 10, 0, 12, "wallet")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rows := group.Shutdown(ctx)
	require.Len(t, rows, 2)
	for _, r := range rows {
		switch r.RequestID {
		case "first":
			require.Equal(t, "unknown", r.Token)
			require.Equal(t, "delivered", r.LogState)
		case "third":
			require.Equal(t, 12, r.Prepaid)
			require.Equal(t, "pending", r.Funding)
		default:
			t.Fatalf("unexpected pending request %s", r.RequestID)
		}
	}
	require.NotEqual(t, rows[0].RequestID, rows[1].RequestID)
	s.Finish(func(wsmanager.SessionInfo) { t.Fatal("timeout recorded twice") })
}

func assertLiveWSGap(t *testing.T, request string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(data), request)
	require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
	_, err = service.RunBillingIssueForPeriod(t.Context(), "2025-11")
	require.ErrorContains(t, err, "gap")
	_, end, err := service.BillingPeriodBounds("2025-11")
	require.NoError(t, err)
	_, err = service.StartLogCleanupTask(end)
	require.ErrorContains(t, err, "pending log writes")
	return string(data)
}

func TestWebSocketInitialReservationOutcome(t *testing.T) {
	for _, mode := range []string{"wallet-lost", "token-lost", "wallet-lost-batch", "token-lost-batch", "wallet-lost-redis", "token-lost-redis", "wallet-rejected", "token-rejected", "wallet-rollback", "token-rollback", "token-low", "wallet-low", "query-failed", "compensation-failed"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) { t.Error("rejected reservation reached upstream") })
			disableWebSocketPerfMetrics(t)
			common.RedisEnabled = strings.HasSuffix(mode, "redis")
			common.BatchUpdateEnabled = strings.HasSuffix(mode, "batch")
			wallet, token := 100000, 3000
			if mode == "token-low" {
				token = 50
				require.NoError(t, model.DB.Model(fixture.token).Update("remain_quota", token).Error)
			}
			if mode == "wallet-low" {
				wallet = 50
				require.NoError(t, model.DB.Model(fixture.user).Update("quota", wallet).Error)
			}
			var fired atomic.Bool
			if mode == "query-failed" {
				require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("fail_ws_user", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" && fired.CompareAndSwap(false, true) {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
			} else if !strings.HasSuffix(mode, "low") {
				table := "users"
				if strings.HasPrefix(mode, "token-") {
					table = "tokens"
				}
				fail := func(tx *gorm.DB) {
					if tx.Statement.Table == table && fired.CompareAndSwap(false, true) || mode == "compensation-failed" && fired.Load() && tx.Statement.Table == "tokens" {
						tx.AddError(context.DeadlineExceeded)
					}
				}
				if strings.Contains(mode, "lost") {
					require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("ws_reserve", fail))
				} else if strings.HasSuffix(mode, "rollback") {
					require.NoError(t, model.DB.Callback().Update().After("gorm:update").Before("gorm:commit_or_rollback_transaction").Register("ws_reserve", fail))
				} else {
					require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("ws_reserve", fail))
				}
			}
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
			require.Equal(t, "error", readResponsesWSTestEvent(t, fixture.client)["type"])
			fixture.closeAndWait(t)
			if !strings.HasSuffix(mode, "low") {
				require.True(t, fired.Load())
			}
			require.Zero(t, fixture.connections.Load())
			if strings.Contains(mode, "lost") || mode == "compensation-failed" {
				note := assertLiveWSGap(t, "responses-ws-billing-ws-0")
				require.Contains(t, note, "phase=reservation attempted=1000")
				require.NotContains(t, note, fixture.token.Key)
				switch {
				case mode == "compensation-failed":
					token -= 1000
					require.Contains(t, note, "funding=rejected token=compensation_unknown")
				case strings.HasPrefix(mode, "wallet"):
					wallet -= 1000
					require.Contains(t, note, "funding=unknown token=compensated")
				default:
					token -= 1000
					require.Contains(t, note, "funding=not_attempted token=unknown")
				}
				files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
				require.NoError(t, err)
				require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
				require.NoError(t, model.StartLogWriter())
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
			require.NoError(t, err)
			require.Empty(t, files)
			require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
			require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
			require.Equal(t, wallet, fixture.user.Quota)
			require.Equal(t, token, fixture.token.RemainQuota)
			var count int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id=? AND type=?", fixture.user.Id, model.LogTypeConsume).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func resolveSocketGap(t *testing.T) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	require.NoError(t, os.Rename(paths[0], paths[0]+".resolved"))
	require.NoError(t, model.StartLogWriter())
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
}

func TestWebSocketViolationFee(t *testing.T) {
	for _, mode := range []string{"normal", "disabled", "zero", "ordinary", "wallet-lost", "token-failed", "token-lost"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			settings := model_setting.GetGrokSettings()
			old := *settings
			t.Cleanup(func() { *settings = old })
			settings.ViolationDeductionEnabled = mode != "disabled"
			settings.ViolationDeductionAmount = 0.00002
			if mode == "zero" {
				settings.ViolationDeductionAmount = 0
			}
			var armed atomic.Bool
			f := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				armed.Store(true)
				msg := service.ContentViolatesUsageMarker
				if mode == "ordinary" {
					msg = "invalid input"
				}
				_ = ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":%q}}`, msg)))
				_, _, _ = ws.ReadMessage()
			})
			disableWebSocketPerfMetrics(t)
			fault := strings.Contains(mode, "lost") || mode == "token-failed"
			if fault {
				var writes atomic.Int32
				table := "tokens"
				if mode == "wallet-lost" {
					table = "users"
				}
				fail := func(tx *gorm.DB) {
					if armed.Load() && tx.Statement.Table == table && writes.Add(1) == 2 {
						tx.AddError(context.DeadlineExceeded)
					}
				}
				if mode == "token-failed" {
					require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("fee_failure", fail))
				} else {
					require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("fee_failure", fail))
				}
			}
			require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
			require.Equal(t, "error", readResponsesWSTestEvent(t, f.client)["type"])
			if fault {
				select {
				case <-f.done:
					t.Fatal("unexpected connection close")
				default:
				}
				note := assertLiveWSGap(t, "responses-ws-billing-ws-0")
				require.Contains(t, note, "phase=violation_fee attempted=10")
				if mode == "wallet-lost" {
					require.Contains(t, note, "funding=unknown token=not_attempted")
				} else {
					require.Contains(t, note, "funding=confirmed token=unknown")
				}
			}
			f.closeAndWait(t)
			if fault {
				resolveSocketGap(t)
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			wallet, token, stats := 0, 0, 0
			if mode == "normal" || fault {
				wallet = 10
			}
			if mode == "normal" || mode == "token-lost" {
				token = 10
			}
			if mode == "normal" {
				stats = 10
			}
			require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
			require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
			require.Equal(t, 100000-wallet, f.user.Quota)
			require.Equal(t, 3000-token, f.token.RemainQuota)
			require.Equal(t, stats, f.user.UsedQuota)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id=? AND type=?", f.user.Id, model.LogTypeConsume).Find(&logs).Error)
			if mode == "normal" {
				require.Len(t, logs, 1)
				require.Equal(t, 10, logs[0].Quota)
				require.Contains(t, logs[0].Other, "violation_fee")
			} else {
				require.Empty(t, logs)
			}
		})
	}
}

func TestWebSocketGroupSupplement(t *testing.T) {
	for _, mode := range []string{"normal", "wallet-lost", "token-lost", "compensation-lost", "compensation-failed", "wallet-rollback", "token-low"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			prev := common.RetryTimes
			common.RetryTimes = 1
			t.Cleanup(func() { common.RetryTimes = prev })
			f := newResponsesWSBillingTest(t, `tier("request", fixed(0.0002))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"done","status":"completed","model":"ws-billing","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`))
				_, _, _ = ws.ReadMessage()
			})
			disableWebSocketPerfMetrics(t)
			configureTokenAutoGroupsTest(t, "5", `["vip","default"]`)
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","auto":"Auto"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"vip":1,"default":2}`))
			require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
			f.token.Group = "auto"
			f.token.CrossGroupRetry = true
			if mode == "token-low" {
				f.token.RemainQuota = 150
			}
			require.NoError(t, f.token.Update())
			var first atomic.Int32
			var channelID int
			reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				first.Add(1)
				if !assert.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id=?", channelID).Update("enabled", false).Error) {
					return
				}
				w.WriteHeader(503)
			}))
			defer reject.Close()
			ch := *f.channel
			ch.Id = 0
			ch.Name = "fail-vip"
			ch.Group = "vip"
			ch.BaseURL = &reject.URL
			require.NoError(t, model.DB.Create(&ch).Error)
			channelID = ch.Id
			require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "ws-billing", ChannelId: ch.Id, Enabled: true}).Error)
			t.Cleanup(func() { model.DB.Where("channel_id=?", ch.Id).Delete(&model.Ability{}); model.DB.Delete(&ch) })
			var walletWrites atomic.Int32
			fail := func(tx *gorm.DB) {
				if first.Load() == 0 {
					return
				}
				if tx.Statement.Table == "users" {
					n := walletWrites.Add(1)
					if n == 1 && (mode == "wallet-lost" || mode == "wallet-rollback") || n == 2 && strings.HasPrefix(mode, "compensation") {
						tx.AddError(context.DeadlineExceeded)
					}
				} else if tx.Statement.Table == "tokens" && mode == "token-lost" {
					tx.AddError(context.DeadlineExceeded)
				}
			}
			if strings.HasPrefix(mode, "compensation") {
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("supplement_token", func(tx *gorm.DB) {
					if first.Load() > 0 && tx.Statement.Table == "tokens" {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
			}
			if mode == "wallet-rollback" || mode == "compensation-failed" {
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("supplement", fail))
			} else {
				require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("supplement", fail))
			}
			require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
			event := readResponsesWSTestEvent(t, f.client)
			require.EqualValues(t, 1, first.Load(), "%v", event)
			if mode == "normal" {
				require.Equal(t, "response.completed", event["type"], "%v", event)
				require.EqualValues(t, 1, f.connections.Load())
			} else {
				require.Equal(t, "error", event["type"])
				require.Zero(t, f.connections.Load())
			}
			uncertain := strings.Contains(mode, "lost") || mode == "compensation-failed"
			if uncertain {
				select {
				case <-f.done:
					t.Fatal("socket closed before inspection")
				default:
				}
				note := assertLiveWSGap(t, "responses-ws-billing-ws-0")
				require.Contains(t, note, "phase=supplement attempted=100")
				require.Contains(t, note, "prepaid=100")
				require.Contains(t, note, "funding_attempt=100")
				switch mode {
				case "wallet-lost":
					require.Contains(t, note, "funding=unknown token=not_attempted")
					require.Contains(t, note, "token_attempt=0 funding_confirmed=100 token_confirmed=100")
				case "token-lost":
					require.Contains(t, note, "funding=confirmed token=unknown")
					require.Contains(t, note, "token_attempt=100 funding_confirmed=100 token_confirmed=100 compensation=confirmed")
				case "compensation-lost", "compensation-failed":
					require.Contains(t, note, "token_attempt=100 funding_confirmed=200 token_confirmed=100")
					if mode == "compensation-lost" {
						require.Contains(t, note, "compensation=unknown")
					} else {
						require.Contains(t, note, "compensation=failed")
					}
				}
			}
			f.closeAndWait(t)
			if uncertain {
				resolveSocketGap(t)
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			wallet, token, stats := 0, 0, 0
			start := 3000
			switch mode {
			case "normal":
				wallet, token, stats = 200, 200, 200
			case "wallet-lost", "compensation-failed":
				wallet, token = 200, 100
			case "token-lost":
				wallet, token = 100, 200
			case "compensation-lost":
				wallet, token = 100, 100
			case "token-low":
				start = 150
			}
			require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
			require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
			require.Equal(t, 100000-wallet, f.user.Quota)
			require.Equal(t, start-token, f.token.RemainQuota)
			require.Equal(t, stats, f.user.UsedQuota)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id=? AND type=?", f.user.Id, model.LogTypeConsume).Find(&logs).Error)
			if mode == "normal" {
				require.Len(t, logs, 1)
				require.Equal(t, 200, logs[0].Quota)
			} else {
				require.Empty(t, logs)
			}
		})
	}
}

func TestWebSocketRevokedDuringSettlement(t *testing.T) {
	for _, mode := range []string{"token", "token-batch", "token-mismatch", "token-hard", "user", "user-db", "user-batch", "user-hard"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			ready, finish := make(chan struct{}), make(chan struct{})
			f := newResponsesWSBillingTest(t, `tier("base",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				close(ready)
				select {
				case <-finish:
				case <-time.After(8 * time.Second):
					return
				}
				_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"revoked","status":"completed","model":"ws-billing","output":[],"usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`))
				_, _, _ = ws.ReadMessage()
			})
			disableWebSocketPerfMetrics(t)
			common.RedisEnabled = mode != "user-db"
			common.BatchUpdateEnabled = strings.HasSuffix(mode, "batch")
			require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.UserSession{}, &model.AuditLog{}))
			if common.BatchUpdateEnabled {
				ok, err := model.TryReserveUserQuota(f.user.Id, 10)
				require.NoError(t, err)
				require.True(t, ok)
				ok, err = model.TryReserveTokenQuota(f.token.Id, f.token.Key, 10, false)
				require.NoError(t, err)
				require.True(t, ok)
			}
			require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				t.Fatal("upstream did not receive request")
			}
			tokenRemoval := strings.HasPrefix(mode, "token")
			if tokenRemoval {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("DELETE", "/api/token/1", nil)
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(f.token.Id)}}
				c.Set("id", f.user.Id)
				DeleteToken(c)
				require.Contains(t, w.Body.String(), `"success":true`)
				if mode == "token-hard" {
					require.NoError(t, model.DB.Unscoped().Delete(f.token).Error)
				}
				if mode == "token-mismatch" {
					require.NoError(t, model.DB.Unscoped().Model(f.token).Update("user_id", f.user.Id+99).Error)
				}
			} else {
				_, err := f.user.Delete()
				require.NoError(t, err)
				if mode == "user-hard" {
					require.NoError(t, model.DB.Unscoped().Delete(f.user).Error)
				}
			}
			close(finish)
			require.Equal(t, "response.completed", readResponsesWSTestEvent(t, f.client)["type"])
			failure := strings.HasSuffix(mode, "hard") || mode == "token-mismatch"
			if failure {
				assertLiveWSGap(t, "responses-ws-billing-ws-0")
			}
			f.closeAndWait(t)
			if failure {
				resolveSocketGap(t)
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			extra := 0
			if common.BatchUpdateEnabled {
				extra = 10
				require.NoError(t, model.FlushSubmissionWallet(f.user.Id))
				require.NoError(t, model.FlushSubmissionToken(f.token.Id))
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id=? AND type=?", f.user.Id, model.LogTypeConsume).Find(&logs).Error)
			if mode != "user-hard" {
				var user model.User
				require.NoError(t, model.DB.Unscoped().First(&user, f.user.Id).Error)
				require.Equal(t, !tokenRemoval, user.DeletedAt.Valid)
				require.Equal(t, 99000-extra, user.Quota)
				require.Len(t, logs, 1)
				require.Equal(t, 1000, logs[0].Quota)
				if !common.BatchUpdateEnabled {
					require.Equal(t, 1000, user.UsedQuota)
				}
			} else {
				require.Empty(t, logs)
			}
			if mode != "token-hard" {
				var token model.Token
				require.NoError(t, model.DB.Unscoped().First(&token, f.token.Id).Error)
				require.Equal(t, tokenRemoval, token.DeletedAt.Valid)
				want := 1000 + extra
				if failure {
					want = 0
				}
				require.Equal(t, 3000-want, token.RemainQuota)
				require.Equal(t, want, token.UsedQuota)
			}
			router := gin.New()
			router.GET("/", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
		})
	}
}

// 发送前补扣走钱包条件更新，Auto 组重试则走普通增量更新。
func TestWebSocketReserveBeforeSubmitOutcome(t *testing.T) {
	for _, mode := range []string{"wallet-lost", "token-lost", "insufficient", "success"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			u, token := setupResponsesWSRequestTest(t)
			require.NoError(t, model.DB.Model(token).Update("remain_quota", 500).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			c.Set(common.RequestIdKey, "before-submit")
			ctx, ws := wsmanager.Gateway.Open(c.Request.Context(), wsmanager.SessionInfo{Kind: wsmanager.KindResponses, RequestID: "before-submit"}, func() {})
			require.NotNil(t, ws)
			c.Request = c.Request.WithContext(ctx)
			info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true}
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, service.PreConsumeBilling(c, 100, info))
			var fired atomic.Bool
			require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("before_submit", func(tx *gorm.DB) {
				if (mode == "wallet-lost" && tx.Statement.Table == "users" || mode == "token-lost" && tx.Statement.Table == "tokens") && fired.CompareAndSwap(false, true) {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			target := 200
			if mode == "insufficient" {
				target = 1001
			}
			err := info.Billing.ReserveBeforeSubmit(target)
			if mode == "success" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			if strings.HasSuffix(mode, "lost") {
				require.True(t, fired.Load())
				require.Error(t, info.Billing.ReserveBeforeSubmit(target))
			}
			info.Billing.Refund(c)
			ws.ReportRequest("before-submit", model.RecordWebSocketGap)
			wallet, remaining := 1000, 500
			if mode == "wallet-lost" {
				wallet, remaining = 800, 400
			}
			if mode == "token-lost" {
				wallet, remaining = 900, 300
			}
			if fired.Load() {
				require.Contains(t, assertLiveWSGap(t, "before-submit"), "phase=supplement attempted=100")
			}
			ws.Finish(model.RecordWebSocketGap)
			if fired.Load() {
				resolveSocketGap(t)
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			require.NoError(t, model.DB.First(u, u.Id).Error)
			require.NoError(t, model.DB.First(token, token.Id).Error)
			require.Equal(t, wallet, u.Quota)
			require.Equal(t, remaining, token.RemainQuota)
		})
	}
}

func TestWebSocketOrdinarySubscriptionRefund(t *testing.T) {
	isolatedWebSockets(t)
	var held atomic.Int64
	f := newResponsesWSBillingTest(t, `tier("request", fixed(0.0002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		var sub model.UserSubscription
		if !assert.NoError(t, model.DB.Where("status=?", "active").Order("id desc").First(&sub).Error) {
			return
		}
		held.Store(sub.AmountUsed)
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"rejected"}}`))
		_, _, _ = ws.ReadMessage()
	})
	disableWebSocketPerfMetrics(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	plan := model.SubscriptionPlan{Title: "ordinary", Enabled: true, TotalAmount: 20000}
	require.NoError(t, model.DB.Create(&plan).Error)
	sub := model.UserSubscription{UserId: f.user.Id, PlanId: plan.Id, AmountUsed: 500, AmountTotal: 20000, EndTime: time.Now().Unix() + 86400, Status: "active"}
	require.NoError(t, model.DB.Create(&sub).Error)
	t.Cleanup(func() {
		model.DB.Where("user_id=?", sub.UserId).Delete(&model.SubscriptionPreConsumeRecord{})
		model.DB.Delete(&sub)
		model.DB.Delete(&plan)
	})
	settings := f.user.GetSetting()
	settings.BillingPreference = "subscription_only"
	require.NoError(t, model.UpdateUserSetting(f.user.Id, settings))
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
	require.Equal(t, "error", readResponsesWSTestEvent(t, f.client)["type"])
	f.closeAndWait(t)
	require.EqualValues(t, 600, held.Load())
	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("user_id=?", sub.UserId).Take(&record).Error)
	require.Equal(t, "refunded", record.Status)
	require.NoError(t, model.RefundSubscriptionPreConsume(record.RequestId))
	require.NoError(t, model.DB.First(&sub, sub.Id).Error)
	require.EqualValues(t, 500, sub.AmountUsed)
	require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
	require.Equal(t, 3000, f.token.RemainQuota)
	require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
}

func TestBillingHTTPReserveBeforeSubmitOutcome(t *testing.T) {
	for _, mode := range []string{"success", "rejected", "wallet-lost", "token-lost", "compensation-lost"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			u, tok := setupResponsesWSRequestTest(t)
			if mode != "rejected" && mode != "compensation-lost" {
				require.NoError(t, model.DB.Model(tok).Update("remain_quota", 500).Error)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
			id := "task-no-socket-" + mode
			c.Set(common.RequestIdKey, id)
			info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tok.Id, TokenKey: tok.Key, RequestId: id, ForcePreConsume: true}
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, service.PreConsumeBilling(c, 100, info))
			var writes atomic.Int32
			require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("http_supplement", func(tx *gorm.DB) {
				if tx.Statement.Table == "users" {
					n := writes.Add(1)
					if mode == "wallet-lost" && n == 1 || mode == "compensation-lost" && n == 2 {
						tx.AddError(context.DeadlineExceeded)
					}
				} else if tx.Statement.Table == "tokens" && mode == "token-lost" {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			err := info.Billing.ReserveBeforeSubmit(200)
			session := info.Billing.(*service.BillingSession)
			if mode == "success" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			lost := strings.HasSuffix(mode, "lost")
			if lost {
				require.ErrorIs(t, err, model.ErrQuotaCommitUnknown)
				require.ErrorIs(t, session.Reserve(300), model.ErrQuotaCommitUnknown)
				require.ErrorIs(t, session.Settle(200), model.ErrQuotaCommitUnknown)
				require.False(t, session.NeedsRefund())
				session.Refund(c)
				relay.RefundFailedRequestBilling(c, info, types.NewError(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed))
				note := assertLiveWSGap(t, id)
				require.Contains(t, note, "phase=supplement attempted=100")
				require.Contains(t, note, "prepaid=100")
				require.NotContains(t, note, tok.Key)
				resolveSocketGap(t)
			} else {
				require.NoError(t, session.RefundAndWait(c, nil))
			}
			wallet, remain := 1000, 500
			switch mode {
			case "rejected":
				remain = 100
			case "wallet-lost":
				wallet, remain = 800, 400
			case "token-lost":
				wallet, remain = 900, 300
			case "compensation-lost":
				wallet, remain = 900, 0
			}
			require.NoError(t, model.DB.First(u, u.Id).Error)
			require.NoError(t, model.DB.First(tok, tok.Id).Error)
			require.Equal(t, wallet, u.Quota)
			require.Equal(t, remain, tok.RemainQuota)
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

// 在钱包批次取连接之前完成一次独立 Token 冲刷，复现后台提交后客户端丢回执。
type batchProbePool struct {
	gorm.ConnPool
	db                        *sql.DB
	ready, started, committed atomic.Bool
	tokenID                   int
	lost                      chan error
	inCommit, release         chan struct{}
}

type lostBatchCommit struct {
	*sql.Tx
	parent *batchProbePool
}

func (tx *lostBatchCommit) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	tx.parent.committed.Store(true)
	if tx.parent.inCommit != nil {
		close(tx.parent.inCommit)
		<-tx.parent.release
	}
	return context.DeadlineExceeded
}
func (p *batchProbePool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	if p.ready.Load() && p.started.CompareAndSwap(false, true) {
		go func() { p.lost <- model.FlushSubmissionToken(p.tokenID) }()
		if p.inCommit != nil {
			<-p.inCommit
		} else if err := <-p.lost; !errors.Is(err, model.ErrQuotaCommitUnknown) {
			return nil, fmt.Errorf("expected lost batch receipt, got %v", err)
		}
	}
	tx, err := p.db.BeginTx(ctx, opts)
	if err == nil && p.started.Load() && !p.committed.Load() {
		return &lostBatchCommit{tx, p}, nil
	}
	return tx, err
}

func TestWebSocketBatchChargeOutcomes(t *testing.T) {
	for _, phase := range []string{"settlement", "violation_fee"} {
		for _, fault := range []string{"token-lookup", "wallet-flush", "token-flush", "token-recheck", "token-in-flight"} {
			t.Run(phase+"/"+fault, func(t *testing.T) {
				isolatedWebSockets(t)
				var armed, fired atomic.Bool
				amount := 1000
				msg := `{"type":"response.completed","response":{"id":"batch","status":"completed","model":"ws-billing","output":[],"usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`
				if phase == "violation_fee" {
					settings := model_setting.GetGrokSettings()
					old := *settings
					t.Cleanup(func() { *settings = old })
					settings.ViolationDeductionEnabled = true
					settings.ViolationDeductionAmount = 0.00002
					amount = 10
					msg = `{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"Content violates usage guidelines"}}`
				}
				f := newResponsesWSBillingTest(t, `tier("base",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
					if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
						return
					}
					armed.Store(true)
					_ = ws.WriteMessage(websocket.TextMessage, []byte(msg))
					_, _, _ = ws.ReadMessage()
				})
				disableWebSocketPerfMetrics(t)
				common.BatchUpdateEnabled = true
				target := "tokens"
				if fault == "wallet-flush" {
					target = "users"
				}
				fail := func(tx *gorm.DB) {
					if armed.Load() && tx.Statement.Table == target && fired.CompareAndSwap(false, true) {
						tx.AddError(context.DeadlineExceeded)
					}
				}
				var blocked *batchProbePool
				if fault == "token-recheck" || fault == "token-in-flight" {
					db := model.DB
					pool, err := db.DB()
					require.NoError(t, err)
					probe := &batchProbePool{ConnPool: pool, db: pool, tokenID: f.token.Id, lost: make(chan error)}
					if fault == "token-in-flight" {
						blocked = probe
						probe.inCommit, probe.release = make(chan struct{}), make(chan struct{})
						defer func() {
							if blocked != nil {
								close(probe.release)
								<-probe.lost
							}
						}()
					}
					model.DB = db.Session(&gorm.Session{Context: t.Context(), NewDB: true})
					model.DB.Statement.ConnPool = probe
					t.Cleanup(func() { model.DB = db })
					require.NoError(t, db.Callback().Query().After("gorm:query").Register("batch_recheck", func(tx *gorm.DB) {
						if !armed.Load() || tx.Statement.Table != "tokens" || !tx.Statement.Unscoped {
							return
						}
						if probe.committed.Load() {
							if fault != "token-in-flight" {
								fail(tx)
							}
							return
						}
						probe.ready.Store(true)
					}))
				} else if fault == "token-lookup" {
					require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("batch_lookup", fail))
				} else {
					require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("batch_flush", fail))
				}
				require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
				var event map[string]any
				if blocked != nil {
					require.NoError(t, f.client.SetReadDeadline(time.Now().Add(12*time.Second)))
					require.NoError(t, f.client.ReadJSON(&event))
					require.True(t, blocked.committed.Load())
					fired.Store(true)
				} else {
					event = readResponsesWSTestEvent(t, f.client)
				}
				if phase == "settlement" {
					require.Equal(t, "response.completed", event["type"])
				} else {
					require.Equal(t, "error", event["type"])
				}
				require.True(t, fired.Load())
				note := assertLiveWSGap(t, "responses-ws-billing-ws-0")
				require.Contains(t, note, fmt.Sprintf("phase=%s attempted=%d", phase, amount))
				wallet, token := amount, amount
				switch fault {
				case "token-lookup":
					token = 0
					require.Contains(t, note, "funding=confirmed token=failed")
					require.Contains(t, note, "funding_flush=flushed token_flush=not_queued")
				case "wallet-flush":
					wallet = 0
					require.Contains(t, note, "funding=queued token=confirmed")
					require.Contains(t, note, "funding_flush=failed token_flush=flushed")
				case "token-recheck", "token-in-flight":
					require.Contains(t, note, "funding=confirmed token=unknown")
					require.Contains(t, note, "funding_flush=flushed token_flush=unknown")
					require.NotContains(t, note, "token=queued")
					if blocked != nil {
						probe := blocked
						blocked = nil
						close(probe.release)
						require.ErrorIs(t, <-probe.lost, model.ErrQuotaCommitUnknown)
					}
				case "token-flush":
					token = 0
					require.Contains(t, note, "funding=confirmed token=queued")
					require.Contains(t, note, "funding_flush=flushed token_flush=failed")
				}
				require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
				require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
				require.Equal(t, 100000-wallet, f.user.Quota)
				require.Equal(t, 3000-token, f.token.RemainQuota)
				f.closeAndWait(t)
				for range 2 {
					require.NoError(t, model.FlushSubmissionWallet(f.user.Id))
					require.NoError(t, model.FlushSubmissionToken(f.token.Id))
				}
				require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
				require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
				require.Equal(t, 100000-amount, f.user.Quota)
				if fault == "token-lookup" {
					require.Equal(t, 3000, f.token.RemainQuota)
				} else {
					require.Equal(t, 3000-amount, f.token.RemainQuota)
				}
				require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
				resolveSocketGap(t)
			})
		}
	}
}

func TestBillingHTTPResponsesIdentityFailure(t *testing.T) {
	for _, tc := range []struct {
		table             string
		hardening, stream bool
	}{
		{"users", false, false}, {"tokens", false, false}, {"users", true, false}, {"tokens", true, true}, {"users", true, true},
	} {
		table := tc.table
		t.Run(fmt.Sprintf("%s/hardened=%t/stream=%t", table, tc.hardening, tc.stream), func(t *testing.T) {
			isolatedWebSockets(t)
			f := newResponsesWSBillingTest(t, `tier("base",200+p*2)`, func(*websocket.Conn, *http.Request) { t.Error("unexpected socket") })
			disableWebSocketPerfMetrics(t)
			common.BatchUpdateEnabled = true
			if tc.hardening {
				enableBillingRemap(t, f)
			}
			ping := tc.stream && table == "users"
			release := make(chan struct{})
			if ping {
				cfg := operation_setting.GetGeneralSetting()
				enabled, interval := cfg.PingIntervalEnabled, cfg.PingIntervalSeconds
				cfg.PingIntervalEnabled, cfg.PingIntervalSeconds = true, 1
				t.Cleanup(func() { cfg.PingIntervalEnabled, cfg.PingIntervalSeconds = enabled, interval })
			}
			var armed, fired atomic.Bool
			var calls atomic.Int32
			f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if ping {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				armed.Store(true)
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"delivered","status":"completed","model":"gpt-4o","output":[],"usage":{"input_tokens":50,"output_tokens":5,"total_tokens":55}}}`+"\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"delivered","status":"completed","model":"gpt-4o","output":[],"usage":{"input_tokens":50,"output_tokens":5,"total_tokens":55}}`)
			}
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("identity_failure", func(tx *gorm.DB) {
				if armed.Load() && tx.Statement.Table == table && tx.Statement.Unscoped && fired.CompareAndSwap(false, true) {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			request, err := http.NewRequest("POST", f.gatewayURL+"/v1/responses", strings.NewReader(fmt.Sprintf(`{"model":"ws-billing","input":"hello","stream":%t}`, tc.stream)))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
			request.Header.Set("Content-Type", "application/json")
			client := &http.Client{Timeout: 8 * time.Second}
			response, err := client.Do(request)
			close(release)
			require.NoError(t, err)
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			select {
			case <-f.httpDone:
			case <-time.After(4 * time.Second):
				t.Fatal("HTTP handler stalled")
			}
			require.True(t, fired.Load(), "%s", body)
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, "pending", response.Trailer.Get("X-Billing-Status"), "%s %v", body, response.Header)
			require.Contains(t, string(body), "delivered")
			if ping {
				require.Contains(t, string(body), ": PING")
			}
			var payload map[string]any
			require.Equal(t, http.StatusOK, response.StatusCode)
			if tc.hardening {
				require.NotContains(t, string(body), "gpt-4o")
				require.Contains(t, string(body), "ws-billing")
			}
			if tc.stream {
				require.Equal(t, 1, strings.Count(string(body), `"type":"response.completed"`))
				for line := range strings.SplitSeq(string(body), "\n") {
					if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
						require.NoError(t, common.UnmarshalJsonStr(data, &payload))
					}
				}
				require.Equal(t, "response.completed", payload["type"])
			} else {
				require.NoError(t, common.Unmarshal(body, &payload))
				require.Equal(t, "delivered", payload["id"])
			}
			note := assertLiveWSGap(t, "responses-http-billing")
			require.Contains(t, note, "expected=150 prepaid=100")
			require.Contains(t, note, "phase=settlement attempted=50")
			if table == "users" {
				require.Contains(t, note, "funding=failed token=not_attempted")
			} else {
				require.Contains(t, note, "funding=confirmed token=failed")
			}
			require.NoError(t, model.FlushSubmissionWallet(f.user.Id))
			require.NoError(t, model.FlushSubmissionToken(f.token.Id))
			require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
			require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
			require.Equal(t, 2900, f.token.RemainQuota)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id=? AND type=?", f.user.Id, model.LogTypeConsume).Find(&logs).Error)
			if table == "users" {
				require.Equal(t, 99900, f.user.Quota)
				require.Empty(t, logs)
			} else {
				require.Equal(t, 99850, f.user.Quota)
				require.Len(t, logs, 1)
				require.Equal(t, 150, logs[0].Quota)
			}
			// 仅补齐已证实未入队的差额，不重发上游请求，也不重扣已冲刷的账户。
			if table == "users" {
				require.NoError(t, model.SettleWalletDelta(f.user.Id, -50))
			}
			require.NoError(t, model.SettleTokenDelta(f.user.Id, f.token.Id, f.token.Key, -50))
			for range 2 {
				require.NoError(t, model.FlushSubmissionWallet(f.user.Id))
				require.NoError(t, model.FlushSubmissionToken(f.token.Id))
			}
			require.NoError(t, model.DB.First(f.user, f.user.Id).Error)
			require.NoError(t, model.DB.First(f.token, f.token.Id).Error)
			require.Equal(t, 99850, f.user.Quota)
			require.Equal(t, 2850, f.token.RemainQuota)
			require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
			resolveSocketGap(t)
		})
	}
}

func enableBillingRemap(t *testing.T, f *responsesWSBillingTest) {
	t.Helper()
	cfg := f.channel.GetOtherSettings()
	cfg.RemapHardening = true
	f.channel.SetOtherSettings(cfg)
	require.NoError(t, model.DB.Model(f.channel).Update("settings", f.channel.OtherSettings).Error)
}

func TestBillingHTTPResponsesRemapRejection(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
		t.Run(path, func(t *testing.T) {
			isolatedWebSockets(t)
			f := newResponsesWSBillingTest(t, `tier("base",200+p*2)`, func(*websocket.Conn, *http.Request) { t.Error("unexpected socket") })
			disableWebSocketPerfMetrics(t)
			enableBillingRemap(t, f)
			var calls atomic.Int32
			var held atomic.Int32
			f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var user model.User
				if assert.NoError(t, model.DB.First(&user, f.user.Id).Error) {
					held.Store(int32(100000 - user.Quota))
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"rejected",`+strings.Repeat(`"model":"gpt-4o",`, 65)+`"output":[],"usage":{"input_tokens":50,"output_tokens":5,"total_tokens":55}}`)
			}
			req, err := http.NewRequest("POST", f.gatewayURL+path, strings.NewReader(`{"model":"ws-billing","input":"hello"}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, 502, resp.StatusCode, "%s", data)
			require.Contains(t, string(data), "upstream_response_too_large")
			require.Empty(t, resp.Trailer.Get("X-Billing-Status"))
			require.EqualValues(t, 1, calls.Load())
			require.Positive(t, held.Load())
			require.EventuallyWithT(t, func(check *assert.CollectT) {
				var user model.User
				var token model.Token
				assert.NoError(check, model.DB.First(&user, f.user.Id).Error)
				assert.NoError(check, model.DB.First(&token, f.token.Id).Error)
				assert.Equal(check, 100000, user.Quota)
				assert.Equal(check, 3000, token.RemainQuota)
				assert.Zero(check, user.UsedQuota)
				assert.Zero(check, token.UsedQuota)
			}, 3*time.Second, 10*time.Millisecond)
			var count int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id=? AND type=?", f.user.Id, model.LogTypeConsume).Count(&count).Error)
			require.Zero(t, count)
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

func TestBillingHTTPResponsesCodingPending(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, extra := range []int{0, 50} {
			t.Run(fmt.Sprintf("stream=%t/delta=%d", stream, extra), func(t *testing.T) {
				isolatedWebSockets(t)
				f := newResponsesWSBillingTest(t, `tier("base",200+p*2)`, func(*websocket.Conn, *http.Request) { t.Error("unexpected socket") })
				disableWebSocketPerfMetrics(t)
				enableBillingRemap(t, f)
				db := model.DB
				require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskBillingLogOutbox{}, &model.Option{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.CodingPlanSeatUsage{}, &model.CodingPlanUsageEvent{}, &model.CodingPlanLedgerBaseline{}, &model.CodingPlanReservation{}, &model.SubscriptionPreConsumeRecord{}, &model.CodingPlanGateCompensation{}, &model.CodingPlanGateEpoch{}, &model.CodingPlanGateRebuildOp{}, &model.CodingPlanGateCheck{}, &model.AuditOutbox{}))
				require.NoError(t, model.SetCodingPlanEnabled(true))
				_, err := model.EnsureCodingPlanGateRecoveryState()
				require.NoError(t, err)
				ready, err := model.CodingPlanGateReady(t.Context())
				require.NoError(t, err)
				require.True(t, ready)
				sub := model.UserSubscription{UserId: f.user.Id, AmountTotal: 1000, Status: "active", StartTime: common.GetTimestamp() - 60, EndTime: common.GetTimestamp() + 3600, CodingEnabled: true, CodingVersion: "v1", CodingTeamSeats: 2, CodingTokenLimit: 3, CodingWindow5hQuota: 500, CodingWindowWeekQuota: 1000, CodingConcurrencyLimit: 2, CodingModelPrefixes: `["ws-billing"]`}
				require.NoError(t, db.Create(&sub).Error)
				seat, err := model.CreateCodingPlanSeat(f.user.Id, sub.Id, model.CodingPlanSeatCreate{Name: "ops", Kind: "project"})
				require.NoError(t, err)
				_, key, err := model.CreateCodingPlanToken(f.user.Id, sub.Id, seat.Id, "ops", 0, nil)
				require.NoError(t, err)
				require.NoError(t, db.Create(&model.Ability{ChannelId: f.channel.Id, Model: "ws-billing", Group: "coding", Enabled: true}).Error)
				t.Cleanup(func() {
					for _, v := range []any{&model.CodingPlanReservation{}, &model.SubscriptionPreConsumeRecord{}, &model.CodingPlanUsageEvent{}, &model.CodingPlanSeatUsage{}, &model.CodingPlanToken{}, &model.CodingPlanSeat{}} {
						require.NoError(t, db.Where("user_subscription_id=?", sub.Id).Delete(v).Error)
					}
					require.NoError(t, db.Delete(&sub).Error)
				})
				var armed, fired atomic.Bool
				var calls atomic.Int32
				f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					armed.Store(true)
					body := fmt.Sprintf(`{"id":"coding-answer","status":"completed","model":"gpt-4o","output":[],"usage":{"input_tokens":%d,"output_tokens":1,"total_tokens":%d}}`, extra, extra+1)
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", body)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, body)
				}
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("fail_coding_after_delivery", func(tx *gorm.DB) {
					_, balance := tx.Statement.Model.(*model.UserSubscription)
					_, projection := tx.Statement.Model.(*model.CodingPlanSeatUsage)
					if armed.Load() && (extra == 0 && projection || extra != 0 && balance) && fired.CompareAndSwap(false, true) {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				req, err := http.NewRequest("POST", f.gatewayURL+"/v1/responses", strings.NewReader(fmt.Sprintf(`{"model":"ws-billing","input":"hello","stream":%t}`, stream)))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "application/json")
				res, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				defer res.Body.Close()
				data, err := io.ReadAll(res.Body)
				require.NoError(t, err)
				require.Equal(t, 200, res.StatusCode, "%s", data)
				require.True(t, fired.Load(), "%s", data)
				require.EqualValues(t, 1, calls.Load())
				require.Equal(t, "pending", res.Trailer.Get("X-Billing-Status"))
				require.NotContains(t, string(data), `"error"`)
				require.Equal(t, 1, strings.Count(string(data), "coding-answer"))
				if stream {
					require.Equal(t, 1, strings.Count(string(data), `"type":"response.completed"`))
				} else {
					var obj map[string]any
					require.NoError(t, common.Unmarshal(data, &obj))
					require.Equal(t, "coding-answer", obj["id"])
				}
				var row model.CodingPlanReservation
				require.NoError(t, db.Where("user_subscription_id=?", sub.Id).Take(&row).Error)
				require.True(t, row.SettlementPending)
				require.EqualValues(t, extra, row.SettlementDelta)
				// APIDUO:billing-fix:BEGIN
				note := assertLiveWSGap(t, row.RequestId)
				require.Contains(t, note, fmt.Sprintf("subscription_id=%d expected=%d prepaid=100", sub.Id, 100+extra))
				require.Contains(t, note, "log=pending phase=coding_consumption")
				// APIDUO:billing-fix:END
				for range 2 {
					require.NoError(t, model.RetryPendingCodingPlanSettlements(50))
				}
				require.NoError(t, db.First(&row, row.Id).Error)
				require.False(t, row.SettlementPending)
				require.EqualValues(t, 100+extra, row.SettledQuota)
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.EqualValues(t, 100+extra, sub.AmountUsed)
				require.NoError(t, model.ReconcileCodingPlanLedger(sub.Id))
				var events int64
				require.NoError(t, db.Model(&model.CodingPlanUsageEvent{}).Where("user_subscription_id=?", sub.Id).Count(&events).Error)
				require.EqualValues(t, 2, events)
				var wallet model.User
				require.NoError(t, db.First(&wallet, f.user.Id).Error)
				require.Equal(t, 100000, wallet.Quota)
				// APIDUO:billing-fix:BEGIN
				require.Equal(t, note, assertLiveWSGap(t, row.RequestId))
				resolveSocketGap(t)
				// APIDUO:billing-fix:END
				require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
			})
		}
	}
}
