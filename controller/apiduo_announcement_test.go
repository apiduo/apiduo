package controller

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupAnnouncementAPI 用内存库跑真实的落库路径。
//
// 这里不 mock model.UpdateOption：公告 API 的价值有一半在于
// 「写完立刻能在 GetConsoleSetting 读到」，换掉那一层就测不到了。
func setupAnnouncementAPI(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	model.DB = db

	previousValue := console_setting.GetConsoleSetting().Announcements
	console_setting.GetConsoleSetting().Announcements = ""
	// UpdateOption 会写 common.OptionMap，测试环境里它是 nil
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if assert.NoError(t, err) {
			assert.NoError(t, sqlDB.Close())
		}
		model.DB = previousDB
		console_setting.GetConsoleSetting().Announcements = previousValue
		common.OptionMap = previousOptionMap
	})

	engine := gin.New()
	engine.GET("/api/announcements", ListAnnouncements)
	engine.GET("/api/announcements/legacy-notice", GetLegacyNotice)
	engine.POST("/api/announcements/import-notice", ImportLegacyNotice)
	engine.GET("/api/announcements/archive", ListAnnouncementArchive)
	engine.GET("/api/display/announcements", GetScreenAnnouncements)
	engine.POST("/api/announcements", CreateAnnouncement)
	engine.PATCH("/api/announcements/:id", UpdateAnnouncement)
	engine.DELETE("/api/announcements/:id", DeleteAnnouncement)
	return engine
}

func announcementRequest(engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

// decodeAnnouncementList 读出接口返回的列表。
func decodeAnnouncementList(t *testing.T, response *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	var payload struct {
		Success bool             `json:"success"`
		Data    []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	require.True(t, payload.Success, "response: %s", response.Body.String())
	return payload.Data
}

func TestCreateAnnouncementAssignsServerSideID(t *testing.T) {
	engine := setupAnnouncementAPI(t)

	first := announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"第一条","publishDate":"2026-11-16T10:00:00+08:00"}`)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())

	// 请求体里带 id 也必须被服务端覆盖，否则调用方能撞 id
	second := announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"id":999,"content":"第二条","publishDate":"2026-11-17T10:00:00+08:00"}`)
	require.Equal(t, http.StatusOK, second.Code, second.Body.String())

	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, "/api/announcements", ""))
	require.Len(t, list, 2)
	assert.Equal(t, 1, announcementID(list[0]))
	assert.Equal(t, 2, announcementID(list[1]), "id 999 must be ignored")
}

func TestUpdateAnnouncementPatchesOnlyGivenFields(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"原文","title":"原标题","publishDate":"2026-11-16T10:00:00+08:00","extra":"保留我"}`)

	patch := announcementRequest(engine, http.MethodPatch, "/api/announcements/1", `{"title":"新标题"}`)
	require.Equal(t, http.StatusOK, patch.Code, patch.Body.String())

	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, "/api/announcements", ""))
	require.Len(t, list, 1)
	assert.Equal(t, "新标题", list[0]["title"])
	assert.Equal(t, "原文", list[0]["content"], "未提供的字段必须保留")
	assert.Equal(t, "保留我", list[0]["extra"])
}

func TestUpdateAnnouncementDropsEmptyOptionalFields(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"正文","title":"标题","publishDate":"2026-11-16T10:00:00+08:00","expiresAt":"2026-11-20T00:00:00+08:00"}`)

	// 前端清空标题时发的是空串
	announcementRequest(engine, http.MethodPatch, "/api/announcements/1", `{"title":"  ","expiresAt":""}`)

	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, "/api/announcements", ""))
	require.Len(t, list, 1)
	assert.NotContains(t, list[0], "title", "空标题必须被删掉，否则列表的回落逻辑失效")
	assert.NotContains(t, list[0], "expiresAt", "空失效时间必须被删掉")
}

func TestDeleteAnnouncement(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"保留","publishDate":"2026-11-16T10:00:00+08:00"}`)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"删除","publishDate":"2026-11-17T10:00:00+08:00"}`)

	response := announcementRequest(engine, http.MethodDelete, "/api/announcements/2", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, "/api/announcements", ""))
	require.Len(t, list, 1)
	assert.Equal(t, "保留", list[0]["content"])
}

func TestAnnouncementMissingIDReturns404(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"唯一一条","publishDate":"2026-11-16T10:00:00+08:00"}`)

	patch := announcementRequest(engine, http.MethodPatch, "/api/announcements/42", `{"title":"x"}`)
	assert.Equal(t, http.StatusNotFound, patch.Code)

	del := announcementRequest(engine, http.MethodDelete, "/api/announcements/42", "")
	assert.Equal(t, http.StatusNotFound, del.Code)
}

// 这条锁的是「新接口没有绕过校验」：expiresAt 早于 publishDate 必须被拒，
// 与 /api/option 那条路径的判断完全一致。
func TestCreateAnnouncementRejectsInvalidWindow(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	response := announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"x","publishDate":"2026-11-16T10:00:00+08:00","expiresAt":"2026-11-10T00:00:00+08:00"}`)
	// 项目的业务错误走 HTTP 200 + success:false，不是 4xx
	assert.Equal(t, http.StatusOK, response.Code)
	var payload struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.False(t, payload.Success, "invalid window must be rejected")
	assert.Contains(t, payload.Message, "expiry must be later")
}

// 管理视角必须看得到已过期的公告，否则过期的改不了也删不掉。
func TestListAnnouncementsIncludesExpired(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	announcementRequest(engine, http.MethodPost, "/api/announcements",
		`{"content":"已结束的维护","publishDate":"2020-01-01T00:00:00+08:00","expiresAt":"2020-01-02T00:00:00+08:00"}`)

	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, "/api/announcements", ""))
	assert.Len(t, list, 1, "管理接口不过滤时间窗口")

	// 而读者侧应当看不到它
	assert.Empty(t, console_setting.GetAnnouncements())
}

// TestAnnouncementFeedRendering 锁的是「正文里的裸尖括号不会毁掉整个订阅源」。
// 公告允许 Markdown/HTML，而 RSS 是机器读的：一条非法 XML 会让所有订阅者
// 解析失败，服务器这边却什么都不报。
func TestAnnouncementFeedRendering(t *testing.T) {
	items := []map[string]any{
		{
			"id":          7,
			"title":       "维护 & 升级",
			"content":     "02:00 <停止> 写入，请重试",
			"publishDate": "2026-11-20T02:00:00+08:00",
			"kind":        "improvement",
			"type":        "warning",
		},
		{
			// 时间解析不了：跳过，而不是猜一个时间让它在时间线上错位
			"id":          8,
			"title":       "broken",
			"content":     "x",
			"publishDate": "not-a-time",
		},
	}

	feed := buildAnnouncementFeed("https://example.com", items)
	if len(feed.Channel.Items) != 1 {
		t.Fatalf("expected 1 item (broken date skipped), got %d", len(feed.Channel.Items))
	}

	body, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), "<停止>") {
		t.Fatal("content must be escaped, not emitted raw")
	}

	// 反序列化回来：既是合法性校验，也确认转义是可逆的
	var back rssFeed
	if err := xml.Unmarshal(body, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.Channel.Items) != 1 {
		t.Fatalf("round trip lost items: %d", len(back.Channel.Items))
	}
	got := back.Channel.Items[0]
	assert.Equal(t, "improvement", got.Category)
	assert.Equal(t, "announcement-7-2026-11-20T02:00:00+08:00", got.GUID.Value)
	if got.Title != "维护 & 升级" {
		t.Fatalf("title round trip: %q", got.Title)
	}
	if !strings.Contains(got.Description, "<停止>") {
		t.Fatalf("description round trip: %q", got.Description)
	}
	if got.GUID.IsPermaLink {
		t.Fatal("guid must be a stable id, not a permalink")
	}
	if !strings.HasPrefix(got.GUID.Value, "announcement-7-") {
		t.Fatalf("guid: %q", got.GUID.Value)
	}
	if got.Link != "https://example.com/announcements" {
		t.Fatalf("link: %q", got.Link)
	}
}

func announcementResult(t *testing.T, response *httptest.ResponseRecorder, wantSuccess bool) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code)
	var result struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
		Message string         `json:"message"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.Equal(t, wantSuccess, result.Success, response.Body.String())
	if !wantSuccess {
		assert.NotEmpty(t, result.Message)
	}
	return result.Data
}

func TestAnnouncementVersionTracksEffectiveChanges(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	const path = "/api/announcements/1"
	console_setting.GetConsoleSetting().Announcements = `[{"id":1,"content":"body","publishDate":"2020-01-01T00:00:00Z","updatedAt":"2021-01-01T00:00:00Z","title":" ","phases":[{"at":"2020-01-01T01:00:00Z","title":"a"},{"at":"2020-01-01T02:00:00Z","title":"b"}]}]`
	for _, patch := range []string{
		`{}`,
		`{"id":999,"updatedAt":"2030-01-01T00:00:00Z"}`,
		`{"content":"body","extra":"","expiresAt":" "}`,
		`{"category":"announcement","type":"default","placements":["popover","dashboard"]}`,
		`{"phases":[{"title":"b","at":"2020-01-01T02:00:00Z","desc":""},{"at":"2020-01-01T01:00:00Z","title":"a"}]}`,
	} {
		item := announcementResult(t, announcementRequest(engine, http.MethodPatch, path, patch), true)
		assert.Equal(t, "2021-01-01T00:00:00Z", item["updatedAt"], patch)
		assert.NotContains(t, item, "title")
		assert.Equal(t, 1, announcementID(item))
	}
	previous := "2021-01-01T00:00:00Z"
	for _, patch := range []string{
		`{"extra":"note"}`,
		`{"extra":""}`,
		`{"placements":["banner"]}`,
		`{"category":"changelog"}`,
		`{"kind":"fix"}`,
		`{"content":"revision"}`,
	} {
		item := announcementResult(t, announcementRequest(engine, http.MethodPatch, path, patch), true)
		version, ok := item["updatedAt"].(string)
		require.True(t, ok)
		require.NotEmpty(t, version)
		assert.NotEqual(t, previous, version, patch)
		previous = version
	}
	feed := buildAnnouncementFeed("https://example.com", console_setting.GetPublicFeed(50))
	require.Len(t, feed.Channel.Items, 1)
	assert.Equal(t, "announcement-1-"+previous, feed.Channel.Items[0].GUID.Value)
	assert.Equal(t, "fix", feed.Channel.Items[0].Category)
}

func TestAnnouncementLegacyWithoutVersionAndInvalidWrites(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	const base = "/api/announcements"
	const old = `[{"id":1,"content":"body","publishDate":"2020-01-01T00:00:00Z"}]`
	console_setting.GetConsoleSetting().Announcements = old
	same := announcementResult(t, announcementRequest(engine, http.MethodPatch, base+"/1", `{"id":1}`), true)
	assert.NotContains(t, same, "updatedAt")
	for _, field := range []string{
		`"source":"legacy_notice"`,
		`"unexpected":42`,
		`"type":1`,
		`"title":false`,
		`"extra":null`,
		`"expiresAt":{}`,
		`"updatedAt":[]`,
		`"phases":[{"at":"2020-01-01T00:00:00Z","title":"T","description":"unknown"}]`,
		`"placements":[]`,
	} {
		announcementResult(t, announcementRequest(engine, http.MethodPost, base, `{"content":"new","publishDate":"2020-01-01T00:00:00Z",`+field+`}`), false)
		announcementResult(t, announcementRequest(engine, http.MethodPatch, base+"/1", "{"+field+"}"), false)
	}
	for _, body := range []string{`null`, `{"content":"   ","publishDate":"2020-01-01T00:00:00Z"}`, `{} {}`} {
		announcementResult(t, announcementRequest(engine, http.MethodPost, base, body), false)
		announcementResult(t, announcementRequest(engine, http.MethodPatch, base+"/1", body), false)
	}
	list := decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, base, ""))
	require.Len(t, list, 1)
	assert.Equal(t, same, list[0])
}

func TestLegacyNoticeImportPreservesSingleLineAndIsIdempotent(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	common.OptionMap["Notice"] = " single line "
	const base = "/api/announcements"
	for range 2 {
		item := announcementResult(t, announcementRequest(engine, http.MethodPost, base+"/import-notice", ""), true)
		assert.Equal(t, "single line", item["content"])
		assert.Equal(t, legacyNoticeSource, item["source"])
		assert.Equal(t, 1, announcementID(item))
	}
	announcementResult(t, announcementRequest(engine, http.MethodPatch, base+"/1", `{"title":"Edited"}`), true)
	result := announcementResult(t, announcementRequest(engine, http.MethodGet, base+"/legacy-notice", ""), true)
	assert.Equal(t, map[string]any{"notice": "single line", "imported": true}, result)
	assert.Len(t, decodeAnnouncementList(t, announcementRequest(engine, http.MethodGet, base, "")), 1)
}

func TestAnnouncementScreenPrivateCacheAndArchiveCursor(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	settings := console_setting.GetConsoleSetting()
	previous := settings.ScreenKey
	t.Cleanup(func() { settings.ScreenKey = previous })
	settings.ScreenKey = "sk-change-me"
	settings.Announcements = `[
    {"content":"invalid","publishDate":"?"},
    {"content":"missing"},
    {"content":"TV","publishDate":"2020-02-01T00:00:00Z","placements":["screen"]},
    {"content":"private","publishDate":"2020-01-01T00:00:00Z"}
    ]`
	const screen = "/api/display/announcements"
	for _, q := range []string{"", "?k=wrong"} {
		assert.Equal(t, 404, announcementRequest(engine, http.MethodGet, screen+q, "").Code)
	}
	res := announcementRequest(engine, http.MethodGet, screen+"?k=sk-change-me", "")
	assert.Equal(t, "private, max-age=30", res.Header().Get("Cache-Control"))
	data := announcementResult(t, res, true)
	require.Len(t, data["items"], 1)
	assert.Contains(t, res.Body.String(), `"TV"`)
	const path = "/api/announcements/archive?limit=1&before=2020-02-01T00:00:00Z"
	page := announcementRequest(engine, http.MethodGet, path, "")
	items := decodeAnnouncementList(t, page)
	require.Len(t, items, 1)
	assert.Equal(t, "private", items[0]["content"])
	assert.Contains(t, page.Body.String(), `"has_more":false`)
}

func TestAnnouncementNonPositiveIDCannotModifyIdlessRecords(t *testing.T) {
	engine := setupAnnouncementAPI(t)
	const original = `[{"content":"legacy","publishDate":"2020-01-01T00:00:00Z"}]`
	console_setting.GetConsoleSetting().Announcements = original
	for _, method := range []string{http.MethodDelete, http.MethodPatch} {
		announcementResult(t, announcementRequest(engine, method, "/api/announcements/0", `{"title":"x"}`), false)
	}
	assert.Equal(t, original, console_setting.GetConsoleSetting().Announcements)
}
