package controller

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
)

// legacyNoticeSource 标在由旧「系统公告」导入的公告上。
//
// 用它判断「已导入」而不是新加一个 option 字段：公告被删掉后导入条会重新出现，
// 那时再导一次也无害；反过来，多一个布尔字段就多一处可能与实际数据不一致的状态。
const legacyNoticeSource = "legacy_notice"

// GetLegacyNotice 给公告页判断是否显示导入条。
//
// 只回两件事：旧文本是什么、是否已经导入过。公告页据此决定渲染还是不渲染 ——
// 大多数部署 Notice 为空，那时整块 UI 不出现，等于没有这个改动。
func GetLegacyNotice(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	notice := strings.TrimSpace(common.OptionMap["Notice"])
	common.OptionMapRWMutex.RUnlock()

	imported := false
	if list, err := readAnnouncements(); err == nil {
		imported = hasLegacyNoticeAnnouncement(list)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"notice":   notice,
			"imported": imported,
		},
	})
}

// ImportLegacyNotice 把旧系统公告变成一条普通公告。
//
// 做三件事：首行当标题、全文当正文、投到仪表盘。旧字段一律不改 ——
// 导入是复制，不是迁移；原文留在库里，需要时可以对照。
func ImportLegacyNotice(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	notice := strings.TrimSpace(common.OptionMap["Notice"])
	common.OptionMapRWMutex.RUnlock()
	if notice == "" {
		common.ApiErrorMsg(c, "There is no legacy notice to import")
		return
	}

	announcementsWriteMu.Lock()
	defer announcementsWriteMu.Unlock()

	list, err := readAnnouncements()
	if err != nil {
		common.ApiErrorMsg(c, "Stored announcements are not valid JSON")
		return
	}
	// 幂等：重复提交不该生成第二条
	for _, item := range list {
		if source, _ := item["source"].(string); source == legacyNoticeSource {
			common.ApiSuccess(c, item)
			return
		}
	}

	title, body := splitLegacyNotice(notice)
	now := time.Now().Format(time.RFC3339)
	payload := map[string]any{
		"id":          nextAnnouncementID(list),
		"title":       title,
		"content":     body,
		"category":    "announcement",
		"type":        "default",
		"publishDate": now,
		"updatedAt":   now,
		"placements":  []string{"dashboard"},
		"source":      legacyNoticeSource,
	}

	if err := persistAnnouncements(append(list, payload)); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, payload)
}

func hasLegacyNoticeAnnouncement(list []map[string]any) bool {
	for _, item := range list {
		if source, _ := item["source"].(string); source == legacyNoticeSource {
			return true
		}
	}
	return false
}

// splitLegacyNotice 把首行当标题，其余当正文。
//
// 只有一行的旧公告很常见（"双十一活动…"），那时标题就是全文，正文留空 ——
// 正文与标题相同会让列表里出现两遍同一句话。
func splitLegacyNotice(notice string) (title string, body string) {
	if idx := strings.IndexAny(notice, "\r\n"); idx > 0 {
		title = strings.TrimSpace(notice[:idx])
		body = strings.TrimSpace(notice[idx:])
		if body == title {
			body = ""
		}
		return title, body
	}
	return notice, ""
}
