/* APIDUO:legacy-unmarked:BEGIN */
package console_setting

import (
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/common"
)

var (
	urlRegex       = regexp.MustCompile(`^https?://(?:(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?|(?:(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?))(?:\:[0-9]{1,5})?(?:/.*)?$`)
	dangerousChars = []string{"<script", "<iframe", "javascript:", "onload=", "onerror=", "onclick="}
	/* APIDUO:announcement:BEGIN */
	// 公告的展示位。存数组而不是枚举：同一条公告可以同时在面板和登录页出现，
	// 这两个不是互斥关系。没有这个字段的存量公告按 dashboard+popover 兜底，
	// 升级不能把已经在面板上的公告变没。
	announcementPlacements = map[string]bool{
		"dashboard": true,
		"popover":   true,
		"banner":    true,
		// login 已停用（未登录不显示公告），白名单保留只为让存量数据仍能保存。
		// 编辑器不再提供这个选项，新公告写不进来。
		"login":  true,
		"screen": true,
	}
	/* APIDUO:announcement:END */
	validColors = map[string]bool{
		"blue": true, "green": true, "cyan": true, "purple": true, "pink": true,
		"red": true, "orange": true, "amber": true, "yellow": true, "lime": true,
		"light-green": true, "teal": true, "light-blue": true, "indigo": true,
		"violet": true, "grey": true, "slate": true,
	}
	slugRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

func parseJSONArray(jsonStr string, formatErrorKey string) ([]map[string]any, error) {
	var list []map[string]any
	if err := common.UnmarshalJsonStr(jsonStr, &list); err != nil {
		return nil, common.NewMessage(formatErrorKey, map[string]any{"error": err.Error()})
	}
	return list, nil
}

func exceedsMaxCharacters(s string, max int) bool {
	return len(utf16.Encode([]rune(s))) > max
}

// itemMessages are the keys of the URL and content checks shared by the
// API info and Uptime Kuma group lists.
type itemMessages struct {
	invalidURL    string
	unparsableURL string
	unsafeContent string
}

var (
	apiInfoMessages = itemMessages{
		invalidURL:    "API info #{{index}} has an invalid URL format",
		unparsableURL: "API info #{{index}} has a URL that cannot be parsed: {{error}}",
		unsafeContent: "API info #{{index}} contains disallowed content",
	}
	groupMessages = itemMessages{
		invalidURL:    "Group #{{index}} has an invalid URL format",
		unparsableURL: "Group #{{index}} has a URL that cannot be parsed: {{error}}",
		unsafeContent: "Group #{{index}} contains disallowed content",
	}
)

func validateURL(urlStr string, index int, messages itemMessages) error {
	if !urlRegex.MatchString(urlStr) {
		return common.NewMessage(messages.invalidURL, map[string]any{"index": index})
	}
	if _, err := url.Parse(urlStr); err != nil {
		return common.NewMessage(messages.unparsableURL, map[string]any{"index": index, "error": err.Error()})
	}
	return nil
}

func checkDangerousContent(content string, index int, messages itemMessages) error {
	lower := strings.ToLower(content)
	for _, d := range dangerousChars {
		if strings.Contains(lower, d) {
			return common.NewMessage(messages.unsafeContent, map[string]any{"index": index})
		}
	}
	return nil
}

func getJSONList(jsonStr string) []map[string]any {
	if jsonStr == "" {
		return []map[string]any{}
	}
	var list []map[string]any
	_ = common.UnmarshalJsonStr(jsonStr, &list)
	return list
}

func ValidateConsoleSettings(settingsStr string, settingType string) error {
	if settingsStr == "" {
		return nil
	}

	switch settingType {
	case "ApiInfo":
		return validateApiInfo(settingsStr)
	case "Announcements":
		return validateAnnouncements(settingsStr)
	case "FAQ":
		return validateFAQ(settingsStr)
	case "UptimeKumaGroups":
		return validateUptimeKumaGroups(settingsStr)
	case "PlazaScenes":
		return ValidatePlazaScenes(settingsStr)
	default:
		return common.NewMessage("Unknown setting type: {{type}}", map[string]any{"type": settingType})
	}
}

func validateApiInfo(apiInfoStr string) error {
	apiInfoList, err := parseJSONArray(apiInfoStr, "Invalid API info format: {{error}}")
	if err != nil {
		return err
	}

	if len(apiInfoList) > 50 {
		return common.NewMessage("API info cannot exceed 50 entries")
	}

	for i, apiInfo := range apiInfoList {
		urlStr, ok := apiInfo["url"].(string)
		if !ok || urlStr == "" {
			return common.NewMessage("API info #{{index}} is missing the URL field", map[string]any{"index": i + 1})
		}
		route, ok := apiInfo["route"].(string)
		if !ok || route == "" {
			return common.NewMessage("API info #{{index}} is missing the route description field", map[string]any{"index": i + 1})
		}
		description, ok := apiInfo["description"].(string)
		if !ok || description == "" {
			return common.NewMessage("API info #{{index}} is missing the description field", map[string]any{"index": i + 1})
		}
		color, ok := apiInfo["color"].(string)
		if !ok || color == "" {
			return common.NewMessage("API info #{{index}} is missing the color field", map[string]any{"index": i + 1})
		}

		if err := validateURL(urlStr, i+1, apiInfoMessages); err != nil {
			return err
		}

		if exceedsMaxCharacters(urlStr, 500) {
			return common.NewMessage("API info #{{index}} URL cannot exceed 500 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(route, 100) {
			return common.NewMessage("API info #{{index}} route description cannot exceed 100 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(description, 200) {
			return common.NewMessage("API info #{{index}} description cannot exceed 200 characters", map[string]any{"index": i + 1})
		}

		if !validColors[color] {
			return common.NewMessage("API info #{{index}} has an invalid color value", map[string]any{"index": i + 1})
		}

		if err := checkDangerousContent(description, i+1, apiInfoMessages); err != nil {
			return err
		}
		if err := checkDangerousContent(route, i+1, apiInfoMessages); err != nil {
			return err
		}
	}
	return nil
}

func GetApiInfo() []map[string]any {
	return getJSONList(GetConsoleSetting().ApiInfo)
}

/* APIDUO:announcement:BEGIN */
func validateAnnouncements(announcementsStr string) error {
	return validateAnnouncementsWithStored(announcementsStr, GetConsoleSetting().Announcements)
}

// validateAnnouncementsWithStored compares legacy-only bad fields against the
// previously stored list; a verbatim legacy migration passes its own value.
func validateAnnouncementsWithStored(announcementsStr string, storedStr string) error {
	/* APIDUO:announcement:END */
	list, err := parseJSONArray(announcementsStr, "Invalid announcements format: {{error}}")
	if err != nil {
		return err
	}
	if len(list) > 100 {
		return common.NewMessage("Announcements cannot exceed 100 entries")
	}
	validTypes := map[string]bool{
		"default": true, "ongoing": true, "success": true, "warning": true, "error": true,
	}
	/* APIDUO:announcement:BEGIN */
	if err := validateAnnouncementText(list, storedStr); err != nil {
		return err
	}
	for i, ann := range list {
		content, ok := ann["content"].(string)
		if !ok || content == "" {
			return common.NewMessage("Announcement #{{index}} is missing the content field", map[string]any{"index": i + 1})
		}
		publishDateAny, exists := ann["publishDate"]
		if !exists {
			return common.NewMessage("Announcement #{{index}} is missing the publish date field", map[string]any{"index": i + 1})
		}
		publishDateStr, ok := publishDateAny.(string)
		if !ok || publishDateStr == "" {
			return common.NewMessage("Announcement #{{index}} publish date cannot be empty", map[string]any{"index": i + 1})
		}
		if _, err := time.Parse(time.RFC3339, publishDateStr); err != nil {
			return common.NewMessage("Announcement #{{index}} has an invalid publish date format", map[string]any{"index": i + 1})
		}
		if t, exists := ann["type"]; exists {
			if typeStr, ok := t.(string); ok {
				if !validTypes[typeStr] {
					return common.NewMessage("Announcement #{{index}} has an invalid type value", map[string]any{"index": i + 1})
				}
			}
		}
		if exceedsMaxCharacters(content, 500) {
			return common.NewMessage("Announcement #{{index}} content cannot exceed 500 characters", map[string]any{"index": i + 1})
		}
		// updatedAt 是已读状态的版本键：改了内容要能重新提醒读者。
		// 缺省表示这条从未被编辑过，读侧会退回「不带版本的 key」。
		if updatedAt, exists := ann["updatedAt"]; exists {
			if updatedAtStr, ok := updatedAt.(string); ok && updatedAtStr != "" {
				if _, err := time.Parse(time.RFC3339, updatedAtStr); err != nil {
					return common.NewMessage("Announcement #{{index}} has an invalid updatedAt format", map[string]any{"index": i + 1})
				}
			}
		}
		if title, exists := ann["title"]; exists {
			if titleStr, ok := title.(string); ok && exceedsMaxCharacters(titleStr, 60) {
				return common.NewMessage("Announcement #{{index}} title cannot exceed 60 characters", map[string]any{"index": i + 1})
			}
		}
		// category 决定这条消息进公告面板还是功能更新横幅。写错就是串台，
		// 所以这里比 title 严格：非字符串也拒绝，不当成「未提供」。
		if category, exists := ann["category"]; exists {
			categoryStr, ok := category.(string)
			if !ok || (categoryStr != "" && categoryStr != "announcement" && categoryStr != "changelog") {
				return common.NewMessage("Announcement #{{index}} has an invalid category", map[string]any{"index": i + 1})
			}
		}
		// kind 是功能更新的变更类型（新增/优化/修复），与公告的 type（严重程度）
		// 是两个维度，不复用 type 就是为了避免「带警告级别的功能更新」。
		if kind, exists := ann["kind"]; exists {
			kindStr, ok := kind.(string)
			if !ok || (kindStr != "" && kindStr != "feature" && kindStr != "improvement" && kindStr != "fix") {
				return common.NewMessage("Announcement #{{index}} has an invalid kind", map[string]any{"index": i + 1})
			}
		}
		if extra, exists := ann["extra"]; exists {
			if extraStr, ok := extra.(string); ok && exceedsMaxCharacters(extraStr, 100) {
				return common.NewMessage("Announcement #{{index}} note cannot exceed 100 characters", map[string]any{"index": i + 1})
			}
		}
		if phases, exists := ann["phases"]; exists {
			if err := validateAnnouncementPhases(phases, i+1); err != nil {
				return err
			}
		}
		/* APIDUO:announcement:BEGIN */
		// 展示位。写错等于公告发到了错误的出口，所以比 title 严格：
		// 非数组、含未知值一律拒绝，不当成「未提供」。
		if placements, exists := ann["placements"]; exists {
			placementList, ok := placements.([]any)
			if !ok {
				return common.NewMessage("Announcement #{{index}} placements must be an array", map[string]any{"index": i + 1})
			}
			if len(placementList) > len(announcementPlacements) {
				return common.NewMessage("Announcement #{{index}} has too many placements", map[string]any{"index": i + 1})
			}
			hasLogin := false
			for _, value := range placementList {
				place, ok := value.(string)
				if !ok || !announcementPlacements[place] {
					return common.NewMessage("Announcement #{{index}} has an invalid placement", map[string]any{"index": i + 1})
				}
				if place == "login" {
					hasLogin = true
				}
			}
			if hasLogin {
				// 登录页在公网，等于对外发布。没有失效时间就会一直挂在那里，
				// 这是这一档唯一能被机器判断的硬约束（「是不是内部信息」判断不了）。
				if expires, _ := ann["expiresAt"].(string); expires == "" {
					return common.NewMessage("An announcement on the login page must have an expiry time", map[string]any{"index": i + 1})
				}
				// 功能更新是「有什么新东西」，不是需要对外告知的运营事项
				if category, _ := ann["category"].(string); category == "changelog" {
					return common.NewMessage("A changelog entry cannot be shown on the login page", map[string]any{"index": i + 1})
				}
				// 登录页是提前告知，不是事故通告。红色留给已登录的控制台。
				if annType, _ := ann["type"].(string); annType == "error" {
					return common.NewMessage("A critical announcement cannot be shown on the login page", map[string]any{"index": i + 1})
				}
			}
		}
		/* APIDUO:announcement:END */
		if expires, exists := ann["expiresAt"]; exists {
			if expiresStr, ok := expires.(string); ok && expiresStr != "" {
				expiresAt, err := time.Parse(time.RFC3339, expiresStr)
				if err != nil {
					return common.NewMessage("Announcement #{{index}} has an invalid expiry time", map[string]any{"index": i + 1})
				}
				// 一发布就过期是配置错误，而不是「立刻隐藏」
				if publishAt, err := time.Parse(time.RFC3339, publishDateStr); err == nil && !expiresAt.After(publishAt) {
					return common.NewMessage("Announcement #{{index}} expiry must be later than its publish date", map[string]any{"index": i + 1})
				}
			}
		}
	}
	return nil
}

// validateAnnouncementPhases checks the optional timeline of one announcement.
//
// A phase is {at: RFC3339, title, desc?}. The list is capped at 8 because the
// dashboard renders it inside a 288px panel — beyond that the reader can no
// longer see the whole sequence, which is the only thing a timeline is for.
func validateAnnouncementPhases(raw any, index int) error {
	phaseList, ok := raw.([]any)
	if !ok {
		return common.NewMessage("Announcement #{{index}} phases must be an array", map[string]any{"index": index})
	}
	if len(phaseList) > 8 {
		return common.NewMessage("Announcement #{{index}} cannot have more than 8 phases", map[string]any{"index": index})
	}
	for j, item := range phaseList {
		phase, ok := item.(map[string]any)
		if !ok {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} must be an object", map[string]any{"index": index, "phase": j + 1})
		}
		at, ok := phase["at"].(string)
		if !ok || at == "" {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} is missing the at field", map[string]any{"index": index, "phase": j + 1})
		}
		if _, err := time.Parse(time.RFC3339, at); err != nil {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} has an invalid at format", map[string]any{"index": index, "phase": j + 1})
		}
		title, ok := phase["title"].(string)
		if !ok || title == "" {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} is missing the title field", map[string]any{"index": index, "phase": j + 1})
		}
		if exceedsMaxCharacters(title, 60) {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} title cannot exceed 60 characters", map[string]any{"index": index, "phase": j + 1})
		}
		if desc, ok := phase["desc"].(string); ok && exceedsMaxCharacters(desc, 200) {
			return common.NewMessage("Announcement #{{index}} phase #{{phase}} description cannot exceed 200 characters", map[string]any{"index": index, "phase": j + 1})
		}
		/* APIDUO:announcement:END */
	}
	return nil
}

func validateFAQ(faqStr string) error {
	list, err := parseJSONArray(faqStr, "Invalid FAQ format: {{error}}")
	if err != nil {
		return err
	}
	if len(list) > 100 {
		return common.NewMessage("FAQ cannot exceed 100 entries")
	}
	for i, faq := range list {
		question, ok := faq["question"].(string)
		if !ok || question == "" {
			return common.NewMessage("FAQ #{{index}} is missing the question field", map[string]any{"index": i + 1})
		}
		answer, ok := faq["answer"].(string)
		if !ok || answer == "" {
			return common.NewMessage("FAQ #{{index}} is missing the answer field", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(question, 200) {
			return common.NewMessage("FAQ #{{index}} question cannot exceed 200 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(answer, 1000) {
			return common.NewMessage("FAQ #{{index}} answer cannot exceed 1000 characters", map[string]any{"index": i + 1})
		}
	}
	return nil
}

/* APIDUO:announcement:BEGIN */
// announcementTime parses one RFC3339 time field of an announcement.
//
// The bool reports whether the field was present and parseable. Callers treat
// "absent or broken" as "no constraint" rather than hiding the notice: a typo
// must not silently remove an active notice from every user's dashboard.
func announcementTime(item map[string]any, field string) (time.Time, bool) {
	raw, exists := item[field]
	if !exists {
		return time.Time{}, false
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// GetAnnouncements returns the announcements that are visible right now.
//
// The window is [publishDate, expiresAt): a notice stays hidden until its
// publish time and disappears once it expires. Admins still see everything in
// the console — they read the raw option value, not this function.
func GetAnnouncements() []map[string]any {
	list := getJSONList(GetConsoleSetting().Announcements)
	now := time.Now()
	visible := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if at, ok := announcementTime(item, "publishDate"); ok && at.After(now) {
			continue
		}
		if at, ok := announcementTime(item, "expiresAt"); ok && !at.After(now) {
			continue
		}
		normalizeLegacyAnnouncement(item)
		visible = append(visible, item)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		ti, _ := announcementTime(visible[i], "publishDate")
		tj, _ := announcementTime(visible[j], "publishDate")
		return ti.After(tj)
	})
	return visible
}

// GetAnnouncementArchive 返回历史公告，按 publishDate 倒序分页。
//
// 与 GetAnnouncements 的区别是「不按有效期过滤」：过期的一并返回，否则归档页
// 永远只有当前那几条。未发布的仍然排除 —— 那件事还没发生。
//
// before 为零值时取第一页；hasMore 表示还有更旧的，调用方拿最后一条的
// publishDate **原样**当下一页的 before。
//
// 「原样」不是措辞讲究：时间字符串格式化会丢掉亚秒精度，重新构造一个
// 「大致相同」的游标会让区间的端点漂移，同一条公告在两页各出现一次。
func GetAnnouncementArchive(before time.Time, limit int) ([]map[string]any, bool) {
	list := getJSONList(GetConsoleSetting().Announcements)
	now := time.Now()
	items := make([]map[string]any, 0, len(list))
	for _, item := range list {
		at, hasTime := announcementTime(item, "publishDate")
		// 没有有效时间的记录无法参与 before 分页。
		if !hasTime || at.After(now) {
			continue
		}
		if !before.IsZero() && !at.Before(before) {
			continue
		}
		normalizeLegacyAnnouncement(item)
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		ti, _ := announcementTime(items[i], "publishDate")
		tj, _ := announcementTime(items[j], "publishDate")
		return ti.After(tj)
	})
	if limit <= 0 || len(items) <= limit {
		return items, false
	}
	return items[:limit], true
}

// GetPublicFeed 返回 RSS 订阅源的内容：只有功能更新。
//
// 运营公告（维护、计费、条款）一律不进公网 —— 读者没登录时不该先收到这些，
// 这是产品决定。功能更新不同：它是「这个平台最近在做什么」，本来就是对外的。
//
// 不按有效期过滤：订阅者要的是时间线，三个月前的版本说明仍然成立。
func GetPublicFeed(limit int) []map[string]any {
	items, _ := GetAnnouncementArchive(time.Time{}, 0)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		category, _ := item["category"].(string)
		if category != "changelog" {
			continue
		}
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// announcementInPlace 判断一条公告是否投到了某个出口。
//
// 没有 placements 字段的存量公告按 dashboard+popover 处理 —— 那是加这个字段
// 之前的行为，升级不能让已经在面板上的公告变没。
func announcementInPlace(item map[string]any, place string) bool {
	raw, tracked := item["placements"]
	if !tracked {
		return place == "dashboard" || place == "popover"
	}
	list, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, value := range list {
		if settled, ok := value.(string); ok && settled == place {
			return true
		}
	}
	return false
}

/* APIDUO:screen-display:BEGIN */
// GetScreenAnnouncements 返回投到 TV 大屏的公告。
//
// 与 GetConsoleAnnouncements 的差别是只看 screen 展示位：大屏挂在公共区域，
// 管理员显式勾选过才该出现在那里。仍按有效期过滤 —— 过期的维护公告
// 留在屏上是错误信息。
func GetScreenAnnouncements() []map[string]any {
	visible := GetAnnouncements()
	out := make([]map[string]any, 0, len(visible))
	for _, item := range visible {
		if item["category"] != "changelog" && announcementInPlace(item, "screen") {
			out = append(out, item)
		}
	}
	return out
}

// GetScreenKey 返回大屏密钥；为空表示未启用。
func GetScreenKey() string {
	return strings.TrimSpace(GetConsoleSetting().ScreenKey)
}

/* APIDUO:screen-display:END */

// 紧急弹窗和功能更新独立于展示位，普通公告只下发控制台三个出口的并集。
func GetConsoleAnnouncements() []map[string]any {
	visible := GetAnnouncements()
	out := make([]map[string]any, 0, len(visible))
	for _, item := range visible {
		if item["category"] == "changelog" || item["type"] == "error" ||
			announcementInPlace(item, "dashboard") ||
			announcementInPlace(item, "popover") ||
			announcementInPlace(item, "banner") {
			out = append(out, item)
		}
	}
	return out
	/* APIDUO:announcement:END */
}

func GetFAQ() []map[string]any {
	return getJSONList(GetConsoleSetting().FAQ)
}

func validateUptimeKumaGroups(groupsStr string) error {
	groups, err := parseJSONArray(groupsStr, "Invalid Uptime Kuma group settings format: {{error}}")
	if err != nil {
		return err
	}

	if len(groups) > 20 {
		return common.NewMessage("Uptime Kuma groups cannot exceed 20 entries")
	}

	nameSet := make(map[string]bool)

	for i, group := range groups {
		categoryName, ok := group["categoryName"].(string)
		if !ok || categoryName == "" {
			return common.NewMessage("Group #{{index}} is missing the category name field", map[string]any{"index": i + 1})
		}
		if nameSet[categoryName] {
			return common.NewMessage("Group #{{index}} category name duplicates another group", map[string]any{"index": i + 1})
		}
		nameSet[categoryName] = true
		urlStr, ok := group["url"].(string)
		if !ok || urlStr == "" {
			return common.NewMessage("Group #{{index}} is missing the URL field", map[string]any{"index": i + 1})
		}
		slug, ok := group["slug"].(string)
		if !ok || slug == "" {
			return common.NewMessage("Group #{{index}} is missing the slug field", map[string]any{"index": i + 1})
		}
		description, ok := group["description"].(string)
		if !ok {
			description = ""
		}

		if err := validateURL(urlStr, i+1, groupMessages); err != nil {
			return err
		}

		if exceedsMaxCharacters(categoryName, 50) {
			return common.NewMessage("Group #{{index}} category name cannot exceed 50 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(urlStr, 500) {
			return common.NewMessage("Group #{{index}} URL cannot exceed 500 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(slug, 100) {
			return common.NewMessage("Group #{{index}} slug cannot exceed 100 characters", map[string]any{"index": i + 1})
		}
		if exceedsMaxCharacters(description, 200) {
			return common.NewMessage("Group #{{index}} description cannot exceed 200 characters", map[string]any{"index": i + 1})
		}

		if !slugRegex.MatchString(slug) {
			return common.NewMessage("Group #{{index}} slug can only contain letters, numbers, underscores and hyphens", map[string]any{"index": i + 1})
		}

		if err := checkDangerousContent(description, i+1, groupMessages); err != nil {
			return err
		}
		if err := checkDangerousContent(categoryName, i+1, groupMessages); err != nil {
			return err
		}
	}
	return nil
}

func GetUptimeKumaGroups() []map[string]any {
	return getJSONList(GetConsoleSetting().UptimeKumaGroups)
}
/* APIDUO:legacy-unmarked:END */
