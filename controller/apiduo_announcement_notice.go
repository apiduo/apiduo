package controller

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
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
// 首行作标题，其余内容作正文，投到仪表盘。旧字段一律不改 ——
// 导入是复制，不是迁移；原文留在库里，需要时可以对照。
func ImportLegacyNotice(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	notice := strings.TrimSpace(common.OptionMap["Notice"])
	common.OptionMapRWMutex.RUnlock()
	if notice == "" {
		common.ApiErrorMsg(c, "There is no legacy notice to import")
		return
	}

	var created map[string]any
	_, err := model.MutateOption(announcementsOptionKey, func(current string) (string, error) {
		created = nil
		list, baseline, err := prepareAnnouncementsForWrite(current)
		if err != nil {
			return "", err
		}
		// 幂等：重复提交不该生成第二条
		for _, item := range list {
			if source, _ := item["source"].(string); source == legacyNoticeSource {
				created = item
				if baseline != current {
					return encodeAnnouncementsUnchecked(list)
				}
				return current, nil
			}
		}

		title, body := splitLegacyNotice(notice)
		now := time.Now().Format(time.RFC3339Nano)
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

		dropEmptyOptionalFields(payload)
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
// 单行或首行超出标题限制时保留全文，由读者端用摘要代替标题。
func splitLegacyNotice(notice string) (title string, body string) {
	if idx := strings.IndexAny(notice, "\r\n"); idx > 0 {
		title = strings.TrimSpace(notice[:idx])
		body = strings.TrimSpace(notice[idx:])
		if title != body && body != "" && len(utf16.Encode([]rune(title))) <= 60 {
			return title, body
		}
	}
	return "", notice
}
