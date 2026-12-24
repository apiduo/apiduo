package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type relayErrorLogTransport func(*http.Request) (*http.Response, error)

func (f relayErrorLogTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type lockedLogBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

// A failed upstream OAuth request carries its query string in *url.Error. The
// final relay error log must mask it while keeping the failure diagnosable.
func TestRelayErrorLogMasksCredentialQuery(t *testing.T) {
	const (
		clientID     = "placeholder-client-id"
		clientSecret = "placeholder-client-secret"
		modelName    = "baidu-oauth-test"
	)
	for _, debug := range []bool{false, true} {
		t.Run(fmt.Sprintf("debug=%t", debug), func(t *testing.T) {
			user, token := setupResponsesWSRequestTest(t)
			previousDebug := common.DebugEnabled
			previousBatch, previousLogs, previousCount, previousQuota := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit
			common.DebugEnabled = debug
			common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = false, true, false, 500000
			saved := map[string]string{}
			require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
				switch key {
				case "billing_setting.billing_mode", "billing_setting.billing_expr", "group_ratio_setting.group_ratio", "perf_metrics_setting.enabled":
					saved[key] = value
				}
				return nil
			}))
			t.Cleanup(func() {
				common.DebugEnabled = previousDebug
				common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = previousBatch, previousLogs, previousCount, previousQuota
				require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
			})
			expressions, err := common.Marshal(map[string]string{modelName: `tier("request", fixed(0))`})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode":    fmt.Sprintf(`{%q:"tiered_expr"}`, modelName),
				"billing_setting.billing_expr":    string(expressions),
				"group_ratio_setting.group_ratio": `{"default":1}`,
				"perf_metrics_setting.enabled":    "false",
			}))

			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
			require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
			require.NoError(t, db.Model(user).Updates(map[string]any{"quota": 100000, "setting": `{"billing_preference":"wallet_only"}`}).Error)
			require.NoError(t, db.Model(token).Update("remain_quota", 10000).Error)
			baseURL := "https://aip.baidubce.com"
			channel := &model.Channel{
				Name:    "baidu-oauth-upstream",
				Type:    constant.ChannelTypeBaidu,
				Key:     clientID + "|" + clientSecret,
				Status:  common.ChannelStatusEnabled,
				Group:   "default",
				Models:  modelName,
				BaseURL: &baseURL,
			}
			require.NoError(t, db.Create(channel).Error)
			require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Model: modelName, Group: "default", Enabled: true}).Error)
			t.Cleanup(func() {
				require.NoError(t, model.LOG_DB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
				require.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
				require.NoError(t, db.Delete(channel).Error)
			})

			service.InitHttpClient()
			httpClient := service.GetHttpClient()
			require.NotNil(t, httpClient)
			previousTransport := httpClient.Transport
			var requestedURL string
			httpClient.Transport = relayErrorLogTransport(func(request *http.Request) (*http.Response, error) {
				requestedURL = request.URL.String()
				return nil, &url.Error{Op: request.Method, URL: request.URL.String(), Err: errors.New("dial tcp: i/o timeout")}
			})
			t.Cleanup(func() { httpClient.Transport = previousTransport })

			var logs lockedLogBuffer
			common.LogWriterMu.Lock()
			previousErrorWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = previousErrorWriter
				common.LogWriterMu.Unlock()
			})

			engine := gin.New()
			engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.ModelRequestRateLimit(), middleware.Distribute(), func(c *gin.Context) {
				c.Set(common.RequestIdKey, "relay-error-mask")
				Relay(c, types.RelayFormatOpenAI)
			})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+modelName+`","messages":[{"role":"user","content":"hi"}]}`))
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(recorder, request)

			require.Contains(t, requestedURL, "client_secret="+clientSecret, "fixture must fail the OAuth token request")
			logged := logs.String()
			assert.True(t, strings.Contains(logged, "relay error:") || strings.Contains(logged, "转发出错:"), logged)
			assert.NotContains(t, logged, clientSecret)
			assert.NotContains(t, logged, clientID)
			// 合并 rc.53 后上游 2802c7a9e 把网络错误细节（URL/查询串/dial 信息）
			// 从对外错误与日志诊断里脱敏移除：日志只剩公开错误文案。
			assert.NotContains(t, logged, "client_id=")
			assert.NotContains(t, logged, "aip.baidubce.com")
			assert.NotContains(t, logged, "dial tcp: i/o timeout")
			assert.Equal(t, http.StatusInternalServerError, recorder.Code)
			var response struct {
				Error struct {
					Message string `json:"message"`
					Code    string `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, string(types.ErrorCodeDoRequestFailed), response.Error.Code)
			assert.NotContains(t, response.Error.Message, clientSecret)
		})
	}
}
