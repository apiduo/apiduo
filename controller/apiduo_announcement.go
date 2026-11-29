package controller

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
)

// 公告的管理视角 CRUD（APIDUO:announcement）。
//
// 与 /api/status 的 console_setting.GetAnnouncements 分工不同：
//   - 那边面向读者，按 [publishDate, expiresAt) 过滤，只看得到当前有效的
//   - 这边面向管理员与 agent，**不过滤**——否则已过期的公告改不了也删不掉
//
// 为什么开新接口而不让 agent 直接 PUT /api/option：
// option 接口是整包覆盖，调用方必须先读全量、改数组、再写回，两个并发请求
// 会互相覆盖。这里按 id 单条写，天然没有这个问题。
const announcementsOptionKey = "console_setting.announcements"

// 公告是单个 JSON 数组，读改写必须串行。进程内互斥只覆盖单实例；
// 多实例部署下仍有窗口，但公告是低频人工操作，不值得为它引入分布式锁。
var announcementsWriteMu sync.Mutex

func readAnnouncements() ([]map[string]any, error) {
	raw := console_setting.GetConsoleSetting().Announcements
	if strings.TrimSpace(raw) == "" {
		return []map[string]any{}, nil
	}
	var list []map[string]any
	if err := common.UnmarshalJsonStr(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// persistAnnouncements 走与 /api/option 完全相同的校验与落库路径，
// 因此这轮为 phases / expiresAt / title 加的规则在这里自动生效。
func persistAnnouncements(list []map[string]any) error {
	encoded, err := common.Marshal(list)
	if err != nil {
		return err
	}
	value := string(encoded)
	if err := console_setting.ValidateConsoleSettings(value, "Announcements"); err != nil {
		return err
	}
	return model.UpdateOption(announcementsOptionKey, value)
}

// announcementID 读整数 id。JSON 解出来的数字是 float64，
// 但同一个值经过 Go 侧写入后可能是 int，两种都要认。
func announcementID(item map[string]any) int {
	switch v := item["id"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

func nextAnnouncementID(list []map[string]any) int {
	maxID := 0
	for _, item := range list {
		if id := announcementID(item); id > maxID {
			maxID = id
		}
	}
	return maxID + 1
}

// dropEmptyOptionalFields 清掉空的可选字段。
//
// 前端把「未填写」序列化成空串时，空 title 会让列表的回落逻辑失效
// （空串是真值，不会走到 getPreviewText），空 expiresAt 则会被当成
// 「有这个字段但解析不了」——虽然过滤逻辑容错，但存脏值没有意义。
func dropEmptyOptionalFields(item map[string]any) {
	for _, key := range []string{"title", "expiresAt", "extra"} {
		if s, ok := item[key].(string); ok && strings.TrimSpace(s) == "" {
			delete(item, key)
		}
	}
}

// ListAnnouncements 返回全部公告，含未到发布时间与已过期的。
func ListAnnouncements(c *gin.Context) {
	list, err := readAnnouncements()
	if err != nil {
		common.ApiErrorMsg(c, "Stored announcements are not valid JSON")
		return
	}
	common.ApiSuccess(c, list)
}

// CreateAnnouncement 新增一条。id 由服务端分配，请求体里的 id 会被忽略。
func CreateAnnouncement(c *gin.Context) {
	var payload map[string]any
	if err := common.DecodeJson(c.Request.Body, &payload); err != nil {
		common.ApiErrorMsg(c, "Invalid parameters")
		return
	}
	dropEmptyOptionalFields(payload)

	announcementsWriteMu.Lock()
	defer announcementsWriteMu.Unlock()

	list, err := readAnnouncements()
	if err != nil {
		common.ApiErrorMsg(c, "Stored announcements are not valid JSON")
		return
	}
	// 服务端分配 id：让调用方决定 id 会撞车，也没法保证单调
	payload["id"] = nextAnnouncementID(list)
	// 创建即「首次发布」，updatedAt 与 publishDate 不一定相同（可以定时发布），
	// 但它是已读状态的版本键，必须存在
	payload["updatedAt"] = time.Now().Format(time.RFC3339)

	if err := persistAnnouncements(append(list, payload)); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, payload)
}

// UpdateAnnouncement 按 id 局部更新：只覆盖请求体里出现的字段。
func UpdateAnnouncement(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorMsg(c, "Invalid announcement id")
		return
	}
	var patch map[string]any
	if err := common.DecodeJson(c.Request.Body, &patch); err != nil {
		common.ApiErrorMsg(c, "Invalid parameters")
		return
	}

	announcementsWriteMu.Lock()
	defer announcementsWriteMu.Unlock()

	list, err := readAnnouncements()
	if err != nil {
		common.ApiErrorMsg(c, "Stored announcements are not valid JSON")
		return
	}
	index := -1
	for i, item := range list {
		if announcementID(item) == id {
			index = i
			break
		}
	}
	if index < 0 {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return
	}

	for key, value := range patch {
		if key == "id" {
			continue
		}
		list[index][key] = value
	}
	dropEmptyOptionalFields(list[index])
	// 改过就换版本：已读 key 是 id + updatedAt，读者会重新看到这条。
	// 不这么做的话，把正文改成另一回事，所有人那边仍然显示「已读」。
	list[index]["updatedAt"] = time.Now().Format(time.RFC3339)

	if err := persistAnnouncements(list); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, list[index])
}

func DeleteAnnouncement(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorMsg(c, "Invalid announcement id")
		return
	}

	announcementsWriteMu.Lock()
	defer announcementsWriteMu.Unlock()

	list, err := readAnnouncements()
	if err != nil {
		common.ApiErrorMsg(c, "Stored announcements are not valid JSON")
		return
	}
	remaining := slices.DeleteFunc(list, func(item map[string]any) bool {
		return announcementID(item) == id
	})
	if len(remaining) == len(list) {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return
	}

	if err := persistAnnouncements(remaining); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

// ListConsoleAnnouncements 是控制台公告的唯一数据源，需要登录。
//
// 从 /api/status 摘出来的原因：那个接口是匿名的，把全部公告（含计费变更、
// 内部运营）一并发给了未登录访客。公告属于「已登录读者」的内容，和站点名、
// 版本号、OAuth 开关不是一类东西，不该混在站点元信息里。
//
// 只回 dashboard/popover/banner 三个出口的并集：只勾 login 的公告在这里
// 不可见，它是给公网那一档的。
func ListConsoleAnnouncements(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    console_setting.GetConsoleAnnouncements(),
	})
}

// ListAnnouncementArchive 返回历史公告，含已过期的，需要登录。
//
// 归档要回答的是「这个平台发过什么」，所以不能复用 GetAnnouncements ——
// 那个函数的口径是「现在要显示什么」，过期即丢。
func ListAnnouncementArchive(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// 解析失败当作第一页：游标是给翻页用的，传坏值不该报错
	before, _ := time.Parse(time.RFC3339, c.Query("before"))

	items, hasMore := console_setting.GetAnnouncementArchive(before, limit)
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     items,
		"has_more": hasMore,
	})
}
