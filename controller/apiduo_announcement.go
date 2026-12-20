package controller

import (
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
)

// 公告的管理视角 CRUD（APIDUO:announcement）。
//
// 管理员看到全部条目，读者 feed 按 [publishDate, expiresAt) 过滤。
const announcementsOptionKey = "console_setting.announcements"

// 公告在 options 表里是单个 JSON 数组，任何写入都是一次读-改-写。
// 所有写入都经 model.MutateOption 在行锁事务内完成，并以数据库当前值为基线，
// 不读本机 console_setting 缓存 —— 缓存要等同步任务/周期重载才追上其它节点。
var errStoredAnnouncementsInvalid = errors.New("Stored announcements are not valid JSON")

func parseAnnouncements(raw string) ([]map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return []map[string]any{}, nil
	}
	var list []map[string]any
	if err := common.UnmarshalJsonStr(raw, &list); err != nil {
		return nil, errStoredAnnouncementsInvalid
	}
	if list == nil {
		return []map[string]any{}, nil
	}
	return list, nil
}

// readAnnouncements 读本机缓存，只用于不写入的展示判断（旧 Notice 是否已导入）。
func readAnnouncements() ([]map[string]any, error) {
	return parseAnnouncements(console_setting.GetConsoleSetting().Announcements)
}

// normalizeAnnouncementIDs 给缺 id、非正整数 id 或重复 id 的旧记录分配新 id。
//
// 单条接口按 id 定位：两条记录共用一个 id 时，改一条会同时改两条，删一条会
// 同时删两条。所以每个写路径都在行锁内先做这次规范化，并随本次写入一起落库。
func normalizeAnnouncementIDs(list []map[string]any) ([]map[string]any, bool) {
	maxID := 0
	for _, item := range list {
		if id := announcementID(item); id > maxID {
			maxID = id
		}
	}
	kept := make(map[int]bool, len(list))
	changed := false
	for i, item := range list {
		id := announcementID(item)
		if id > 0 && !kept[id] {
			kept[id] = true
			continue
		}
		maxID++
		updated := maps.Clone(item)
		updated["id"] = maxID
		list[i] = updated
		kept[maxID] = true
		changed = true
	}
	return list, changed
}

// prepareAnnouncementsForWrite 解析数据库当前值并规范化 id，返回可编辑的列表与
// 校验旧坏字段时的基线（规范化后的当前数据，保证 id 对齐）。
func prepareAnnouncementsForWrite(current string) ([]map[string]any, string, error) {
	list, err := parseAnnouncements(current)
	if err != nil {
		return nil, "", err
	}
	normalized, changed := normalizeAnnouncementIDs(list)
	if !changed {
		return normalized, current, nil
	}
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return nil, "", err
	}
	return normalized, string(encoded), nil
}

// encodeAnnouncements 序列化并走与 /api/option 相同的校验，旧坏字段以 baseline
// 为豁免基线（baseline 来自同一次行锁读到的数据库值）。
func encodeAnnouncements(list []map[string]any, baseline string) (string, error) {
	encoded, err := common.Marshal(list)
	if err != nil {
		return "", err
	}
	value := string(encoded)
	if err := console_setting.ValidateAnnouncementsAgainstStored(value, baseline); err != nil {
		return "", err
	}
	return value, nil
}

// encodeAnnouncementsUnchecked 只序列化不重新校验：用于补 id 这类内部修复，
// 原数据已通过启动迁移的旧值校验，不该被新写入规则挡住。
func encodeAnnouncementsUnchecked(list []map[string]any) (string, error) {
	encoded, err := common.Marshal(list)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func writeAnnouncementMutationError(c *gin.Context, err error) {
	if errors.Is(err, errStoredAnnouncementsInvalid) {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	common.ApiError(c, err)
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

// 功能更新没有级别、时效窗口与展示位，与编辑器提交的口径一致：
// 单条写入时把 changelog 上不该存在的字段剥掉，避免公告转更新后残留旧值。
func dropChangelogOnlyFields(item map[string]any) {
	if category, _ := item["category"].(string); category != "changelog" {
		return
	}
	for _, key := range []string{"type", "placements", "phases", "expiresAt"} {
		delete(item, key)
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
	if revision["category"] == "changelog" {
		for _, key := range []string{"type", "placements", "phases", "expiresAt"} {
			delete(revision, key)
		}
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
//
// 读取在行锁事务里进行，顺带把存量旧记录缺 id / 重复 id 补齐并落库，
// 之后单条写接口按 id 定位才有唯一目标。
func ListAnnouncements(c *gin.Context) {
	var list []map[string]any
	_, err := model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		parsed, err := parseAnnouncements(current)
		if err != nil {
			return "", err
		}
		normalized, changed := normalizeAnnouncementIDs(parsed)
		list = normalized
		if !changed {
			return current, nil
		}
		return encodeAnnouncementsUnchecked(normalized)
	})
	if err != nil {
		writeAnnouncementMutationError(c, err)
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
	dropChangelogOnlyFields(payload)

	var created map[string]any
	_, err := model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		list, baseline, err := prepareAnnouncementsForWrite(current)
		if err != nil {
			return "", err
		}
		// 服务端分配 id：让调用方决定 id 会撞车，也没法保证单调
		payload["id"] = nextAnnouncementID(list)
		// 创建即「首次发布」，updatedAt 与 publishDate 不一定相同（可以定时发布），
		// 但它是已读状态的版本键，必须存在
		payload["updatedAt"] = time.Now().Format(time.RFC3339Nano)
		value, err := encodeAnnouncements(append(list, payload), baseline)
		if err != nil {
			return "", err
		}
		created = payload
		return value, nil
	})
	if err != nil {
		writeAnnouncementMutationError(c, err)
		return
	}
	common.ApiSuccess(c, created)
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

	var result map[string]any
	var notFound bool
	_, err = model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		notFound = false
		list, baseline, err := prepareAnnouncementsForWrite(current)
		if err != nil {
			return "", err
		}
		index := -1
		for i, item := range list {
			if announcementID(item) == id {
				index = i
				break
			}
		}
		if index < 0 {
			notFound = true
			if baseline != current {
				return encodeAnnouncementsUnchecked(list)
			}
			return current, nil
		}
		previous := list[index]
		updated := maps.Clone(previous)
		maps.Copy(updated, patch)
		dropEmptyOptionalFields(updated)
		dropChangelogOnlyFields(updated)
		if reflect.DeepEqual(previous, updated) {
			result = previous
			if baseline != current {
				return encodeAnnouncementsUnchecked(list)
			}
			return current, nil
		}
		if !reflect.DeepEqual(announcementRevision(previous), announcementRevision(updated)) {
			updated["updatedAt"] = time.Now().Format(time.RFC3339Nano)
		}
		list[index] = updated
		value, err := encodeAnnouncements(list, baseline)
		if err != nil {
			return "", err
		}
		result = updated
		return value, nil
	})
	if err != nil {
		writeAnnouncementMutationError(c, err)
		return
	}
	if notFound {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return
	}
	common.ApiSuccess(c, result)
}

func DeleteAnnouncement(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "Invalid announcement id")
		return
	}

	var deleted bool
	_, err = model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		deleted = false
		list, baseline, err := prepareAnnouncementsForWrite(current)
		if err != nil {
			return "", err
		}
		remaining := slices.DeleteFunc(list, func(item map[string]any) bool {
			return announcementID(item) == id
		})
		if len(remaining) == len(list) {
			if baseline != current {
				return encodeAnnouncementsUnchecked(list)
			}
			return current, nil
		}
		deleted = true
		return encodeAnnouncements(remaining, baseline)
	})
	if err != nil {
		writeAnnouncementMutationError(c, err)
		return
	}
	if !deleted {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

// updateAnnouncementsOption 处理 /api/option 对公告 option 的整包写入。
//
// 公告是单个 JSON 文档：整包 PUT 是盲写，调用方手里是读取时的快照。所以
// 必须携带 expected_value（读取时服务端返回的原始串），在行锁事务内与数据库
// 当前值比对：一致才校验并写入；缺失基线或基线不一致返回 409，由客户端重新
// 读取后再来。管理端编辑器平时走单条 /api/announcements 接口，不依赖整包写。
func updateAnnouncementsOption(c *gin.Context, value string, expected *string) {
	if expected == nil {
		common.ApiErrorStatus(c, http.StatusConflict,
			errors.New("Announcements are written through /api/announcements; PUT /api/option requires expected_value"),
			gin.H{"code": "ANNOUNCEMENT_BASELINE_REQUIRED"})
		return
	}
	_, err := model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		if current != *expected {
			return "", model.ErrOptionWriteConflict
		}
		if err := console_setting.ValidateAnnouncementsAgainstStored(value, current); err != nil {
			return "", err
		}
		return value, nil
	})
	if errors.Is(err, model.ErrOptionWriteConflict) {
		common.ApiErrorStatus(c, http.StatusConflict,
			errors.New("Announcements were changed by another save; reload and try again"),
			gin.H{"code": "ANNOUNCEMENT_CONFLICT"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "option.update", map[string]any{"key": announcementsOptionKey})
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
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
