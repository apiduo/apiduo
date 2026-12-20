package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlaygroundSubmitUpstreamBody(t *testing.T) {
	require.NoError(t, i18n.Init())
	t.Setenv("TEST_CHANNEL_SQL_DSN", "")
	setupChannelCreateTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskBillingLogOutbox{}))
	oldPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"pg-chat":0,"pg-video":0}`))
	const metricOption = "perf_metrics_setting.enabled"
	oldMetric := config.GlobalConfig.ExportAllConfigs()[metricOption]
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{metricOption: oldMetric})) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{metricOption: "false"}))
	user := model.User{Username: "playground", AffCode: "pgtest", Group: "default", Quota: 100000}
	user.SetSetting(kitdto.UserSetting{BillingPreference: "wallet_only", QuotaWarningEnabled: new(false)})
	require.NoError(t, db.Create(&user).Error)
	service.InitHttpClient()

	for _, tc := range []struct {
		model, path string
		channelType int
		handler     gin.HandlerFunc
	}{
		{"pg-chat", "/pg/chat/completions", constant.ChannelTypeOpenAI, Playground},
		{"pg-video", "/pg/video/generations", constant.ChannelTypeAdvancedAsync, PlaygroundVideo},
	} {
		t.Run(tc.model, func(t *testing.T) {
			received := make(chan string, 1)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				received <- string(body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"upstream-id","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			}))
			t.Cleanup(up.Close)
			ch := model.Channel{Type: tc.channelType, Name: tc.model, Models: tc.model, Group: "default", BaseURL: &up.URL, Status: common.ChannelStatusEnabled}
			ch.SetSetting(kitdto.ChannelSettings{PassThroughBodyEnabled: true})
			if tc.channelType == constant.ChannelTypeAdvancedAsync {
				ch.SetOtherSettings(kitdto.ChannelOtherSettings{AdvancedAsync: &kitdto.AdvancedAsyncConfig{
					Submit: kitdto.AdvancedAsyncSubmit{UpstreamPath: "/submit"},
					Query:  kitdto.AdvancedAsyncQuery{UpstreamPath: "/query"},
					Fields: kitdto.AdvancedAsyncFields{TaskIDPath: []string{"id"}, StatusPath: []string{"status"}},
				}})
			}
			require.NoError(t, db.Create(&ch).Error)
			require.NoError(t, ch.AddAbilities(db))
			router := gin.New()
			router.POST(tc.path, func(c *gin.Context) {
				c.Set("id", user.Id)
				common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, user.Group)
				defer common.CleanupBodyStorage(c)
				c.Next()
			}, middleware.PlaygroundPathAlias(), middleware.Distribute(), tc.handler)
			fields := `"model":"` + tc.model + `","messages":[{"role":"user","content":"hi"}],"seed":9007199254740993, "extra":{"group":"keep","text":"\u96ea"}`
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{`+fields+`,"group":"default"}`))
			req.Header.Set("Content-Type", gin.MIMEJSON)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.True(t, w.Code >= 200 && w.Code < 300, "HTTP %d %s", w.Code, w.Body.String())
			select {
			case body := <-received:
				assert.Equal(t, "{"+fields+"}", body)
			default:
				t.Fatalf("upstream received no request: HTTP %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestPlaygroundVideoFetchErrorStatus(t *testing.T) {
	db := setupTaskBillingDatabase(t)
	user := model.User{Username: "viewer", Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	task := model.Task{TaskID: "existing", UserId: user.Id, Status: model.TaskStatusSuccess, Platform: "missing-adaptor"}
	require.NoError(t, db.Create(&task).Error)
	for _, tc := range []struct {
		path, id, code string
		status         int
	}{
		{"/pg/video/generations/missing", "missing", "task_not_exist", http.StatusNotFound},
		// The OpenAI video response format requires a registered adaptor.
		{"/v1/videos/existing", "existing", "invalid_channel_id", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
		c.Params = gin.Params{{Key: "task_id", Value: tc.id}}
		c.Set("id", user.Id)
		middleware.PlaygroundPathAlias()(c)
		PlaygroundVideoFetch(c)
		assert.Equal(t, tc.status, w.Code)
		var taskErr dto.TaskError
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &taskErr))
		assert.Equal(t, tc.code, taskErr.Code)
	}
}
