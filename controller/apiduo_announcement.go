package controller

import (
	"maps"
	"net/http"
	"reflect"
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
// 管理员看到全部条目，读者 feed 按 [publishDate, expiresAt) 过滤。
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

// 客户端只可写业务字段。id、updatedAt 由服务端控制，source 仅供旧公告导入。
func decodeAnnouncementWrite(c *gin.Context) (map[string]any, bool) {
	var fields map[string]any
	if err := common.DecodeJsonBody(c.Request.Body, &fields); err != nil || fields == nil {
		return nil, false
	}
	for key, value := range fields {
		switch key {
		case "id":
		case "content", "type", "title", "extra", "publishDate", "expiresAt", "updatedAt", "category", "kind":
			text, ok := value.(string)
			if !ok || (key == "content" && strings.TrimSpace(text) == "") {
				return nil, false
			}
		case "placements":
			if places, ok := value.([]any); !ok || len(places) == 0 {
				return nil, false
			}
		case "phases":
			phases, ok := value.([]any)
			if !ok {
				return nil, false
			}
			for _, raw := range phases {
				phase, ok := raw.(map[string]any)
				if !ok {
					return nil, false
				}
				for field, v := range phase {
					if _, ok := v.(string); !ok || (field != "at" && field != "title" && field != "desc") {
						return nil, false
					}
				}
			}
		default:
			return nil, false
		}
	}
	delete(fields, "id")
	delete(fields, "updatedAt")
	return fields, true
}

func dropEmptyOptionalFields(item map[string]any) {
	for _, key := range []string{"title", "expiresAt", "extra", "kind", "category"} {
		if s, ok := item[key].(string); ok && strings.TrimSpace(s) == "" {
			delete(item, key)
		}
	}
}

func announcementText(item map[string]any, key string) string {
	value, _ := item[key].(string)
	return strings.TrimSpace(value)
}

// 新旧条目均来自 JSON 解码。只比较业务字段，排除数值 id、版本及导入标记。
// 展示位按集合比较，时间线按时间稳定排序，同一时刻的阶段保留录入顺序。
func announcementRevision(item map[string]any) map[string]any {
	revision := maps.Clone(item)
	delete(revision, "id")
	delete(revision, "updatedAt")
	delete(revision, "source")
	dropEmptyOptionalFields(revision)
	if revision["category"] == "announcement" {
		delete(revision, "category")
	}
	if revision["type"] == "default" {
		delete(revision, "type")
	}
	for _, key := range []string{"title", "extra"} {
		if value, ok := revision[key].(string); ok {
			revision[key] = strings.TrimSpace(value)
		}
	}
	places, exists := item["placements"]
	if !exists {
		places = []any{"dashboard", "popover"}
	}
	set := map[string]bool{}
	if values, ok := places.([]any); ok {
		for _, v := range values {
			if place, ok := v.(string); ok {
				set[place] = true
			}
		}
	}
	revision["placements"] = set
	raw, _ := item["phases"].([]any)
	phases := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		phase, ok := v.(map[string]any)
		if !ok {
			continue
		}
		phases = append(phases, map[string]any{
			"at":    phase["at"],
			"title": announcementText(phase, "title"),
			"desc":  announcementText(phase, "desc"),
		})
	}
	slices.SortStableFunc(phases, func(a, b map[string]any) int {
		ta, _ := time.Parse(time.RFC3339, announcementText(a, "at"))
		tb, _ := time.Parse(time.RFC3339, announcementText(b, "at"))
		return ta.Compare(tb)
	})
	revision["phases"] = phases
	return revision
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
	payload, ok := decodeAnnouncementWrite(c)
	if !ok {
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
	payload["updatedAt"] = time.Now().Format(time.RFC3339Nano)

	if err := persistAnnouncements(append(list, payload)); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, payload)
}

// UpdateAnnouncement 按 id 局部更新：只覆盖请求体里出现的字段。
func UpdateAnnouncement(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "Invalid announcement id")
		return
	}
	patch, ok := decodeAnnouncementWrite(c)
	if !ok {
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

	previous := list[index]
	updated := maps.Clone(previous)
	maps.Copy(updated, patch)
	dropEmptyOptionalFields(updated)
	if reflect.DeepEqual(previous, updated) {
		common.ApiSuccess(c, previous)
		return
	}
	if !reflect.DeepEqual(announcementRevision(previous), announcementRevision(updated)) {
		updated["updatedAt"] = time.Now().Format(time.RFC3339Nano)
	}
	list[index] = updated

	if err := persistAnnouncements(list); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, list[index])
}

func DeleteAnnouncement(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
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
// 除按展示位筛选的普通公告，还包括独立的紧急弹窗与功能更新。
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
