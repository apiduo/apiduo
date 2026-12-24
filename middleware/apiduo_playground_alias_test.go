package middleware

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Playground 的 /pg 前缀只是另一种凭据，请求本身与 /v1 同形。中间件负责把
// 路径就地归一化，让下游所有判定点（模式、渠道路径过滤、路由表）只看 /v1。
func TestPlaygroundPathAliasRewritesPath(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name      string
		method    string
		in        string
		wantPath  string
		wantQuery string
	}{
		{"chat", http.MethodPost, "/pg/chat/completions", "/v1/chat/completions", ""},
		{"images edits keeps query", http.MethodPost, "/pg/images/edits?group=default", "/v1/images/edits", "group=default"},
		{"video submit", http.MethodPost, "/pg/video/generations", "/v1/video/generations", ""},
		{"video fetch", http.MethodGet, "/pg/video/generations/abc123", "/v1/video/generations/abc123", ""},
		// 对外入口原样通过，不能被顺手牵羊。
		{"v1 untouched", http.MethodPost, "/v1/chat/completions", "/v1/chat/completions", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(tc.method, tc.in, nil)
			original := c.Request.URL.Path

			PlaygroundPathAlias()(c)

			assert.Equal(t, tc.wantPath, c.Request.URL.Path)
			assert.Equal(t, tc.wantQuery, c.Request.URL.RawQuery)
			assert.Empty(t, c.Request.URL.RawPath)
			assert.Equal(t, c.Request.URL.RequestURI(), c.Request.RequestURI)

			got := playgroundClientPath(c)
			if strings.HasPrefix(original, "/pg") {
				// playground 请求：真实路径必须留住，供日志回显。
				assert.Equal(t, original, got)
			} else {
				assert.Empty(t, got, "对外入口不该被记成 playground")
			}
		})
	}
}

func TestDistributePlaygroundGroup(t *testing.T) {
	require.NoError(t, i18n.Init())
	originalGroups := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"vip":"VIP","retired":"Retired","special":"Special","zero":"Zero","blocked":"Blocked","auto":"Auto"}`))
	autoGroups := setting.AutoGroups2JsonString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups)) })
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip"]`))
	ratios, overrides := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(overrides))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"vip":0.5,"zero":0,"blocked":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"default":{"special":0.75,"private":0.5,"blocked":-1}}`))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	}))
	t.Cleanup(upstream.Close)

	originalDB, mainType, logType := model.DB, common.MainDatabaseType(), common.LogDatabaseType()
	originalPath, master, cache := common.SQLitePath, common.IsMasterNode, common.MemoryCacheEnabled
	t.Cleanup(func() {
		model.DB = originalDB
		common.SetDatabaseTypes(mainType, logType)
		common.SQLitePath, common.IsMasterNode, common.MemoryCacheEnabled = originalPath, master, cache
	})
	t.Setenv("SQL_DSN", "")
	common.SQLitePath, common.IsMasterNode, common.MemoryCacheEnabled = t.TempDir()+"/groups.db", false, false
	require.NoError(t, model.InitDB())
	db, err := model.DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	channels := map[string]int{}
	for _, group := range []string{"default", "vip", "retired", "special", "zero", "private", "blocked"} {
		channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: group, Models: "media"}
		require.NoError(t, model.DB.Create(channel).Error)
		require.NoError(t, model.DB.Create(&model.Ability{Group: group, Model: "media", ChannelId: channel.Id, Enabled: true}).Error)
		channels[group] = channel.Id
	}

	for _, tc := range []struct {
		path, group, wantGroup string
		wantStatus             int
		form                   bool
	}{
		{"/pg/chat/completions", "vip", "vip", http.StatusOK, false},
		{"/pg/images/generations", "vip", "vip", http.StatusOK, false},
		{"/pg/images/generations", "vip", "vip", http.StatusOK, true},
		{"/pg/images/generations", "", "default", http.StatusOK, false},
		{"/pg/images/edits", "vip", "vip", http.StatusOK, true},
		{"/pg/images/edits", "vip", "vip", http.StatusOK, false},
		{"/pg/video/generations", "vip", "vip", http.StatusOK, false},
		{"/pg/images/generations", "private", "default", http.StatusForbidden, false},
		{"/pg/images/generations", "retired", "default", http.StatusForbidden, false},
		{"/pg/images/generations", "default", "default", http.StatusForbidden, false},
		{"/pg/images/generations", "zero", "default", http.StatusForbidden, false},
		{"/pg/images/generations", "blocked", "default", http.StatusForbidden, false},
		{"/pg/images/generations", "special", "special", http.StatusOK, false},
		{"/pg/images/generations", "auto", "auto", http.StatusOK, false},
		{"/v1/images/generations", "vip", "default", http.StatusOK, false},
	} {
		t.Run(tc.path+"/"+tc.group, func(t *testing.T) {
			const fields = `"model":"media", "seed":9007199254740993, "extra":{"group":"keep","text":"\u96ea"}`
			cleanBody := "{" + fields + "}"
			body := bytes.NewBufferString(fmt.Sprintf(`{%s,"group":%q}`, fields, tc.group))
			contentType := gin.MIMEJSON
			if tc.path == "/pg/images/edits" && !tc.form {
				body = bytes.NewBufferString(fmt.Sprintf(`{%s,"group":%q,"gr\u006fup":%q}`, fields, tc.group, tc.group))
			}
			if tc.form {
				body.Reset()
				form := multipart.NewWriter(body)
				require.NoError(t, form.WriteField("model", "media"))
				require.NoError(t, form.WriteField("prompt", "  雪\r\n"))
				file, err := form.CreateFormFile("image", "ref.png")
				require.NoError(t, err)
				_, err = io.WriteString(file, "\x00\xffimage bytes")
				require.NoError(t, err)
				cleanBody = body.String() + "\r\n--" + form.Boundary() + "--\r\n"
				require.NoError(t, form.WriteField("group", tc.group))
				require.NoError(t, form.Close())
				contentType = form.FormDataContentType()
			}
			originalBody := body.String()
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, body)
			c.Request.Header.Set("Content-Type", contentType)
			c.Request.Header.Set("Accept-Language", "en")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")

			PlaygroundPathAlias()(c)
			Distribute()(c)
			assert.Positive(t, c.GetInt64(relaycommon.ApiduoAdmissionAtKey))

			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			assert.Equal(t, tc.wantGroup, common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
			if tc.wantStatus == http.StatusForbidden {
				assert.Contains(t, recorder.Body.String(), "No permission to access this group")
			} else {
				channelGroup := tc.wantGroup
				if channelGroup == "auto" {
					channelGroup = "vip"
					assert.Equal(t, channelGroup, common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
				}
				assert.Equal(t, channels[channelGroup], common.GetContextKeyInt(c, constant.ContextKeyChannelId))
				replayed, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				if !strings.HasPrefix(tc.path, "/pg/") {
					assert.Equal(t, originalBody, string(replayed))
					return
				}
				assert.Equal(t, cleanBody, string(replayed))
				if !strings.HasPrefix(tc.path, "/pg/images/") {
					return
				}
				storage, err := common.GetBodyStorage(c)
				require.NoError(t, err)
				info := &relaycommon.RelayInfo{
					ChannelMeta:    &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: upstream.URL},
					RelayMode:      relayconstant.Path2RelayMode(c.Request.URL.Path),
					RequestURLPath: c.Request.URL.Path,
				}
				resp, err := (&openai.Adaptor{}).DoRequest(c, info, common.NewReplayableBodyReader(storage))
				require.NoError(t, err)
				response := resp.(*http.Response)
				defer response.Body.Close()
				received, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				assert.Equal(t, cleanBody, string(received))
			}
		})
	}

	t.Run("auto resolves to a negative override", func(t *testing.T) {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["blocked"]`))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/pg/chat/completions", strings.NewReader(`{"model":"media","group":"auto"}`))
		c.Request.Header.Set("Content-Type", gin.MIMEJSON)
		c.Request.Header.Set("Accept-Language", "en")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		PlaygroundPathAlias()(c)
		Distribute()(c)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), "No permission to access this group")
	})
}

// IsPlayground 决定计费的独立分支，判定必须与路径改写同时成立。
func TestPlaygroundClientPathSurvivesRewrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/pg/images/generations", nil)

	require.Nil(t, c.Request.Context().Value(constant.ApiduoClientPathKey{}))
	PlaygroundPathAlias()(c)
	require.Equal(t, "/pg/images/generations", c.Request.Context().Value(constant.ApiduoClientPathKey{}))
}
