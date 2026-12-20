package console_setting

import (
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ValidateLegacyAnnouncements validates an old option value that the startup
// migration copies verbatim. The value is its own baseline: legacy-only bad
// fields must not make migration drop the whole Announcements option.
func ValidateLegacyAnnouncements(announcementsStr string) error {
	return validateAnnouncementsWithStored(announcementsStr, announcementsStr)
}

// ValidateAnnouncementsAgainstStored 用指定的存量值作为旧坏字段的豁免基线。
// 行锁事务内的写入必须传入刚从数据库读到的当前值，而不是本机可能落后的内存副本。
func ValidateAnnouncementsAgainstStored(announcementsStr, storedStr string) error {
	return validateAnnouncementsWithStored(announcementsStr, storedStr)
}

// 整包保存会重新校验所有行。旧版允许空白正文和非字符串可选字段，
// 只豁免已存公告中同一条目未改过的坏值，避免一条旧数据阻断其余公告的发布。
// 单条 API 另在解码时检查所有显式传入的字段。
func validateAnnouncementText(list []map[string]any, storedStr string) error {
	var stored []map[string]any
	for i, item := range list {
		for _, field := range []string{"content", "type", "title", "extra", "updatedAt", "expiresAt"} {
			value, exists := item[field]
			if !exists {
				continue
			}
			text, ok := value.(string)
			if ok && (field != "content" || strings.TrimSpace(text) != "") {
				continue
			}
			if stored == nil {
				stored = getJSONList(storedStr)
			}
			if unchangedLegacyField(stored, item, field) {
				continue
			}
			if field == "content" {
				return common.NewMessage("Announcement #{{index}} is missing the content field", map[string]any{"index": i + 1})
			}
			return common.NewMessage("Announcement #{{index}} field {{field}} must be a string", map[string]any{"index": i + 1, "field": field})
		}
	}
	return nil
}

func unchangedLegacyField(stored []map[string]any, item map[string]any, field string) bool {
	for _, old := range stored {
		if old["id"] != nil {
			if !reflect.DeepEqual(item["id"], old["id"]) {
				continue
			}
		} else if !reflect.DeepEqual(old["content"], item["content"]) || !reflect.DeepEqual(old["publishDate"], item["publishDate"]) {
			continue
		}
		if value, ok := old[field]; ok && reflect.DeepEqual(value, item[field]) {
			return true
		}
	}
	return false
}

// 只处理下发副本，避免旧数据中的对象被当作文本渲染，不改写原始 option。
func normalizeLegacyAnnouncement(item map[string]any) {
	for _, field := range []string{"type", "title", "extra", "updatedAt", "expiresAt"} {
		if _, ok := item[field].(string); !ok {
			delete(item, field)
		}
	}
	phases, _ := item["phases"].([]any)
	for _, v := range phases {
		phase, _ := v.(map[string]any)
		if _, ok := phase["desc"].(string); !ok {
			delete(phase, "desc")
		}
	}
}
