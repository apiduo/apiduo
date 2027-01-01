// APIDUO:contact-support: own controller file (no upstream edits).
package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/contact_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ── 公开端点（无鉴权，挂在 /api/apiduo/contact*） ───────────────────────

// GetPublicContactConfig GET /api/apiduo/contact
// 只返回当前 Host 对应 site_key 的已发布配置，且仅在第一期开放白名单（main）内下发。
func GetPublicContactConfig(c *gin.Context) {
	siteKey := contact_setting.ResolveSiteKeyForHost(c.Request.Host)
	pub := model.GetPublishedPublicForSite(siteKey)
	c.Header("Cache-Control", "public, max-age=30")
	c.Header("Vary", "Host")
	common.ApiSuccess(c, pub)
}

type contactInquiryRequest struct {
	ClientToken string `json:"client_token"`
	InquiryType string `json:"inquiry_type"`
	Company     string `json:"company"`
	ContactName string `json:"contact_name"`
	ContactWay  string `json:"contact_way"`
	Scale       string `json:"scale"`
	Description string `json:"description"`
	Website     string `json:"website"` // 蜜罐字段：真人不可见，机器人填了直接丢弃
}

var allowedInquiryTypes = map[string]bool{
	"business": true, "enterprise": true, "invoice": true, "partnership": true, "media": true, "support": true,
}

// CreatePublicContactInquiry POST /api/apiduo/contact-inquiries
func CreatePublicContactInquiry(c *gin.Context) {
	siteKey := contact_setting.ResolveSiteKeyForHost(c.Request.Host)
	if !contact_setting.IsRolledOutSite(siteKey) {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Business inquiries are not open on this site"), gin.H{"code": "SITE_NOT_ROLLED_OUT"})
		return
	}
	pub := model.GetPublishedPublicForSite(siteKey)
	if !pub.Enabled || !pub.HasForm {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Business inquiry form is currently disabled"), gin.H{"code": "FORM_DISABLED"})
		return
	}

	var req contactInquiryRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	// 蜜罐命中：不报错暴露规则，返回看似成功但不落库
	if strings.TrimSpace(req.Website) != "" {
		common.ApiSuccess(c, gin.H{"ticket_no": "ACCEPTED", "status": "received"})
		return
	}

	req.ClientToken = strings.TrimSpace(req.ClientToken)
	if len(req.ClientToken) < 8 || len(req.ClientToken) > 80 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"), gin.H{"code": "INVALID_CLIENT_TOKEN"})
		return
	}
	req.InquiryType = strings.TrimSpace(req.InquiryType)
	if req.InquiryType == "" {
		req.InquiryType = "business"
	}
	if !allowedInquiryTypes[req.InquiryType] {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"), gin.H{"code": "INVALID_INQUIRY_TYPE"})
		return
	}
	req.Company = cleanInquiryField(req.Company, 160)
	req.ContactName = cleanInquiryField(req.ContactName, 80)
	req.ContactWay = cleanInquiryField(req.ContactWay, 160)
	req.Scale = cleanInquiryField(req.Scale, 80)
	req.Description = cleanInquiryField(req.Description, 4000)
	if req.ContactName == "" || req.ContactWay == "" || req.Description == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"), gin.H{"code": "REQUIRED_FIELDS_MISSING"})
		return
	}
	// 拒绝在需求单正文里粘贴明文 API Key（防客户误发造成二次泄露）
	if containsPlaintextKey(req.Description) || containsPlaintextKey(req.ContactWay) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Please remove full API keys from your message. Revoke leaked keys in console instead."), gin.H{"code": "PLAINTEXT_KEY_DETECTED"})
		return
	}

	// 幂等短路放在 IP 限流之前：已达频控上限的客户端重试同一 client_token 时，仍应拿回自己的原单号而非 429。
	if existing, err := model.FindInquiryByClientToken(req.ClientToken); err == nil && existing != nil {
		common.ApiSuccess(c, gin.H{"ticket_no": existing.TicketNo, "status": existing.Status, "duplicated": true})
		return
	}

	ipHash := sha256Hex(c.ClientIP())
	limit := pub.FormIPLimit
	if limit <= 0 {
		limit = 3
	}
	cnt, err := model.CountRecentInquiriesByIPHash(ipHash, time.Now().Add(-time.Hour))
	if err == nil && cnt >= int64(limit) {
		common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many requests"), gin.H{"code": "INQUIRY_RATE_LIMITED"})
		return
	}

	in := &model.BizInquiry{
		TicketNo:    fmt.Sprintf("BIZ-%s-%04d", time.Now().Format("20060102"), time.Now().Nanosecond()%10000),
		ClientToken: req.ClientToken,
		SiteKey:     siteKey,
		InquiryType: req.InquiryType,
		Company:     req.Company,
		ContactName: req.ContactName,
		ContactWay:  req.ContactWay,
		Scale:       req.Scale,
		Description: req.Description,
		Status:      "new",
		Assignee:    "",
		IPHash:      ipHash,
	}
	saved, created, err := model.CreateInquiryIdempotent(in)
	if err != nil {
		common.SysError(common.LogText("failed to create business inquiry: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Failed to submit inquiry"), gin.H{"code": "INQUIRY_CREATE_FAILED"})
		return
	}

	// 仅新创建的单子触发企微内部群机器人通知（幂等防重）；未配置 webhook 时只落库不报错
	if created {
		go notifyWeComInquiry(saved, siteKey)
	}

	common.ApiSuccess(c, gin.H{"ticket_no": saved.TicketNo, "status": saved.Status, "duplicated": !created})
}

func cleanInquiryField(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	// 去除控制字符（保留换行和 tab）
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || r >= 32 {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	r := []rune(out)
	if len(r) > maxRunes {
		out = string(r[:maxRunes])
	}
	return out
}

func containsPlaintextKey(s string) bool {
	low := strings.ToLower(s)
	idx := strings.Index(low, "sk-")
	for idx >= 0 && idx+3 < len(low) {
		rest := low[idx+3:]
		run := 0
		for _, ch := range rest {
			if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
				run++
				if run >= 16 {
					return true
				}
			} else {
				break
			}
		}
		next := strings.Index(rest, "sk-")
		if next < 0 {
			break
		}
		idx += 3 + next
	}
	return false
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func notifyWeComInquiry(in *model.BizInquiry, siteKey string) {
	// 只按「已发布（Published）」快照里的通知配置外发；草稿里的 webhook 未经发布绝不可生效。
	env := model.GetPublishedContactEnvelope()
	if env == nil {
		return
	}
	r := env.Tree.Resolve(siteKey, "")
	hook := strings.TrimSpace(r.Inquiries.WecomWebhook)
	if hook == "" {
		return
	}
	// 推送脱敏摘要（不含完整联系方式? 商务机器人内部群需要联系方式才能跟进，仅推内部指定企微机器人 HTTPS 域）
	text := fmt.Sprintf("新的商务合作需求单\n编号：%s\n类型：%s\n公司：%s\n联系人：%s\n联系方式：%s\n规模：%s\n说明：%s\n请到后台「联系与客服 → 商务收件箱」处理。",
		in.TicketNo, in.InquiryType, in.Company, in.ContactName, in.ContactWay, in.Scale, truncateRunes(in.Description, 300))
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": text},
	}
	body, _ := json.Marshal(payload)
	req, reqErr := http.NewRequest(http.MethodPost, hook, bytes.NewReader(body))
	if reqErr != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		common.SysError(common.LogText("failed to push business inquiry notification to WeCom webhook: %v", err))
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// ── 管理端点（RootAuth + PAT scope contact:read / contact:write） ────────

func contactOperatorLabel(c *gin.Context) string {
	id := c.GetInt("id")
	username := c.GetString("username")
	if username != "" {
		return fmt.Sprintf("%s (uid:%d)", username, id)
	}
	if c.GetBool("use_access_token") {
		return fmt.Sprintf("PAT(uid:%d)", id)
	}
	return fmt.Sprintf("uid:%d", id)
}

func contactErr(c *gin.Context, err error) {
	var conflict *model.ContactRevisionConflictError
	var draftConflict *model.ContactDraftConflictError
	switch {
	case errors.As(err, &conflict):
		common.ApiErrorStatus(c, http.StatusConflict, err, gin.H{"code": "REVISION_CONFLICT", "expected_revision": conflict.Expected, "current_revision": conflict.Current})
	case errors.As(err, &draftConflict):
		// 不返回原始草稿内容（避免泄露内部配置），前端收到后重新拉取最新草稿并提示用户确认
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("contact draft has been modified by another session; please reload"), gin.H{"code": "DRAFT_CONFLICT"})
	case errors.Is(err, model.ErrContactReleaseNotFound) || errors.Is(err, model.ErrInquiryNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, err, gin.H{"code": "NOT_FOUND"})
	default:
		msg := err.Error()
		if strings.Contains(msg, "invalid") || strings.Contains(msg, "required") || strings.Contains(msg, "must") || strings.Contains(msg, "exceeds") || strings.Contains(msg, "unsupported") || strings.Contains(msg, "too many") {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(msg), gin.H{"code": "INVALID_CONFIG"})
			return
		}
		common.SysError(common.LogText("contact admin operation failed: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Contact configuration operation failed"), gin.H{"code": "INTERNAL_ERROR"})
	}
}

// 计算草稿相对线上的变更摘要（用于发布抽屉与预览）。
func summarizeContactDiff(draft, published contact_setting.Tree) map[string]any {
	summary := gin.H{}
	for _, sk := range []string{contact_setting.MainSiteKey} {
		pubR := published.Resolve(sk, "")
		drR := draft.Resolve(sk, "")
		changes := []string{}
		pubSecMap := map[string]contact_setting.Section{}
		for _, s := range pubR.Sections {
			pubSecMap[s.ID] = s
		}
		drSeen := map[string]bool{}
		for _, ds := range drR.Sections {
			drSeen[ds.ID] = true
			ps, ok := pubSecMap[ds.ID]
			if !ok {
				changes = append(changes, fmt.Sprintf("新增分组 %s", ds.Title))
				continue
			}
			if ps.Title != ds.Title || len(ps.Items) != len(ds.Items) || ps.Enabled != ds.Enabled || ps.Origin != ds.Origin {
				changes = append(changes, fmt.Sprintf("调整分组「%s」（渠道 %d → %d，来源 %s → %s）", ds.Title, len(ps.Items), len(ds.Items), ps.Origin, ds.Origin))
			} else {
				for i := range ps.Items {
					if ps.Items[i].Type != ds.Items[i].Type || ps.Items[i].Enabled != ds.Items[i].Enabled || fmt.Sprint(ps.Items[i].Fields) != fmt.Sprint(ds.Items[i].Fields) {
						changes = append(changes, fmt.Sprintf("修改分组「%s」中的渠道", ds.Title))
						break
					}
				}
			}
		}
		for _, ps := range pubR.Sections {
			if !drSeen[ps.ID] {
				changes = append(changes, fmt.Sprintf("移除/隐藏分组「%s」", ps.Title))
			}
		}
		if pubR.Title != drR.Title || pubR.Subtitle != drR.Subtitle || pubR.Enabled != drR.Enabled {
			changes = append(changes, "更新区块总开关或标题说明文案")
		}
		if pubR.FallbackEmail != drR.FallbackEmail || pubR.ReplyHours != drR.ReplyHours || pubR.BizSLA != drR.BizSLA {
			changes = append(changes, "更新服务时间 / 响应时效 / 兜底邮箱")
		}
		if pubR.Placements != drR.Placements {
			changes = append(changes, "调整展示位开关（首页 / 页脚 / 控制台帮助）")
		}
		if len(changes) > 0 {
			summary[sk] = changes
		}
	}
	return summary
}

func contactPublishedRevision(c *gin.Context) int64 {
	env := model.GetPublishedContactEnvelope()
	if env == nil {
		return 0
	}
	return env.Revision
}

// GetContactSettingAdmin GET /api/apiduo/admin/contact-setting
func GetContactSettingAdmin(c *gin.Context) {
	draft := model.GetDraftContactTree()
	env := model.GetPublishedContactEnvelope()
	var pubTree contact_setting.Tree
	rev := int64(0)
	if env != nil {
		pubTree = env.Tree
		rev = env.Revision
	} else {
		pubTree = contact_setting.DefaultTree()
	}
	// 返回净化后的 draft（包含 webhook，管理端需要看）与 published
	common.ApiSuccess(c, gin.H{
		"draft":              draft,
		"draft_json":         mustMarshalTree(draft),
		"published":          pubTree,
		"published_revision": rev,
		"published_meta":     env,
		"diff_summary":       summarizeContactDiff(draft, pubTree),
		"channel_types":      contact_setting.ChannelTypes(),
		"profiles":           contact_setting.Profiles(),
		"rollout_site_keys":  contact_setting.RolloutSiteKeys,
		"permissions": gin.H{
			"can_publish": true, // RootAuth 已拦截非 Root；PAT 的 scope 是否含写权限由前端结合 token scopes 展示
		},
	})
}

func mustMarshalTree(t contact_setting.Tree) string {
	b, _ := common.Marshal(t)
	return string(b)
}

// UpdateContactDraft PUT /api/apiduo/admin/contact-setting/draft
// 请求体：{ "expected_published_revision": <int64>, "draft": <Tree>, "base_draft_json": "<读取草稿时的原始 JSON 基线，必填校验>" }
func UpdateContactDraft(c *gin.Context) {
	var req struct {
		ExpectedPublishedRevision *int64               `json:"expected_published_revision"`
		Draft                     contact_setting.Tree `json:"draft"`
		BaseDraftJSON             string               `json:"base_draft_json"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"), gin.H{"code": "INVALID_PARAMETERS"})
		return
	}
	if req.ExpectedPublishedRevision == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("expected_published_revision is required"), gin.H{"code": "EXPECTED_REVISION_REQUIRED"})
		return
	}
	curPubRev := contactPublishedRevision(c)
	if *req.ExpectedPublishedRevision != curPubRev {
		contactErr(c, &model.ContactRevisionConflictError{Expected: *req.ExpectedPublishedRevision, Current: curPubRev})
		return
	}
	// base_draft_json 并发锁：若两个管理员同时基于同一草稿编辑，后提交者收到 409 不覆盖前者
	_, err := model.MutateContactDraft(req.BaseDraftJSON, func(cur contact_setting.Tree) (contact_setting.Tree, error) {
		// cur 为事务内最新草稿；若 req.BaseDraftJSON 与之不一致 MutateContactDraft 已在上游拦截返回 409
		return contact_setting.ParseTree(mustMarshalTree(req.Draft))
	})
	if err != nil {
		contactErr(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"draft":              model.GetDraftContactTree(),
		"published_revision": curPubRev,
		"saved_at":           time.Now().Unix(),
	})
}

// PreviewContactDraft POST /api/apiduo/admin/contact-setting/preview
// 只读 PAT 即可调用：传任意草稿 Tree，返回按三层继承求值并净化后的公开预览（绝不写库、剥离 webhook）。
func PreviewContactDraft(c *gin.Context) {
	var req struct {
		Draft       *contact_setting.Tree `json:"draft"`
		SiteKey     string                `json:"site_key"`
		ProfileKey  string                `json:"profile_key"`
		ForceEnable bool                  `json:"force_enable"` // 预览时临时开启总开关（仅返回预览结构）
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.Draft == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters: draft is required"), gin.H{"code": "INVALID_PARAMETERS"})
		return
	}
	norm, err := contact_setting.ParseTree(mustMarshalTree(*req.Draft))
	if err != nil {
		contactErr(c, err)
		return
	}
	sk := contact_setting.NormalizeSiteKey(req.SiteKey)
	// 预览非开放站点：管理面允许预览生效后的渲染效果（标明 preview_only，不影响线上公开接口）
	profOverride := strings.TrimSpace(req.ProfileKey)
	resolved := norm.Resolve(sk, profOverride)
	if req.ForceEnable {
		normCopy := norm
		gf := normCopy.Global.Fields
		gf["enabled"] = true
		normCopy.Global.Fields = gf
		pubPreview := normCopy.BuildPublic(sk, profOverride, time.Now())
		// 非开放站点在管理面预览时返回完整渲染结构，前端标注「预览专用（该站点未公开开放）」
		if !contact_setting.IsRolledOutSite(sk) && req.SiteKey != "" {
			pubPreview.RolledOut = true
		}
		common.ApiSuccess(c, gin.H{"public_preview": pubPreview, "resolved": resolved, "preview_only": true, "persisted": false})
		return
	}
	pubPreview := norm.BuildPublic(sk, profOverride, time.Now())
	if !contact_setting.IsRolledOutSite(sk) && sk != contact_setting.MainSiteKey {
		// 管理面预览其它站点时，返回 BuildPublic 的内部预览内容（临时绕过公开闸门，仅 HTTP 响应内有效，绝不写缓存）
		innerPub := buildInternalPreview(norm, sk, profOverride)
		innerPub.RolledOut = false
		common.ApiSuccess(c, gin.H{"public_preview": innerPub, "resolved": resolved, "preview_only": true, "persisted": false})
		return
	}
	common.ApiSuccess(c, gin.H{"public_preview": pubPreview, "resolved": resolved, "preview_only": true, "persisted": false})
}

func buildInternalPreview(t contact_setting.Tree, sk, prof string) contact_setting.PublicConfig {
	// 临时借 main 标识计算 Section 结构，再替换 SiteKey 为被预览站点（不写回树）
	r := t.Resolve(sk, prof)
	out := contact_setting.PublicConfig{
		Enabled: r.Enabled, SiteKey: sk, RolledOut: false, ProfileKey: r.ProfileKey,
		Title: r.Title, Subtitle: r.Subtitle, FallbackEmail: r.FallbackEmail,
		ReplyHours: r.ReplyHours, BizSLA: r.BizSLA, Placements: r.Placements,
		HasForm: r.HasForm, Sections: []contact_setting.Section{},
	}
	if !out.Enabled {
		out.Placements = contact_setting.Placements{}
		return out
	}
	nowLocal := time.Now().In(time.Local).Format("2006-01-02T15:04:05")
	for _, sec := range r.Sections {
		if !sec.Enabled {
			continue
		}
		sCopy := sec
		sCopy.Items = []contact_setting.Item{}
		for _, it := range sec.Items {
			if !it.Enabled {
				continue
			}
			if it.Type == "status_banner" {
				f := it.Fields
				st, en := "", ""
				if s, ok := f["starts_at"].(string); ok {
					st = s
				}
				if s, ok := f["ends_at"].(string); ok {
					en = s
				}
				if st != "" && st > nowLocal {
					continue
				}
				if en != "" && en <= nowLocal {
					continue
				}
			}
			sCopy.Items = append(sCopy.Items, it)
		}
		if len(sCopy.Items) > 0 {
			out.Sections = append(out.Sections, sCopy)
		}
	}
	return out
}

// PublishContactSetting POST /api/apiduo/admin/contact-setting/publish
func PublishContactSetting(c *gin.Context) {
	var req struct {
		ExpectedRevision *int64 `json:"expected_revision"`
		Note             string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.ExpectedRevision == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("expected_revision and note are required"), gin.H{"code": "INVALID_PARAMETERS"})
		return
	}
	if strings.TrimSpace(req.Note) == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Release note is required"), gin.H{"code": "NOTE_REQUIRED"})
		return
	}
	env, err := model.PublishContactDraft(*req.ExpectedRevision, req.Note, contactOperatorLabel(c), nil)
	if err != nil {
		contactErr(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"revision": env.Revision, "published_at": env.PublishedAt, "note": env.Note})
}

// RollbackContactSetting POST /api/apiduo/admin/contact-setting/rollback
func RollbackContactSetting(c *gin.Context) {
	var req struct {
		TargetRevision   int64  `json:"target_revision"`
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.ExpectedRevision == nil || req.TargetRevision <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("target_revision and expected_revision are required"), gin.H{"code": "INVALID_PARAMETERS"})
		return
	}
	env, err := model.RollbackContactToRevision(req.TargetRevision, *req.ExpectedRevision, contactOperatorLabel(c))
	if err != nil {
		contactErr(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"revision": env.Revision, "published_at": env.PublishedAt, "note": env.Note})
}

// ListContactReleasesAdmin GET /api/apiduo/admin/contact-setting/releases
func ListContactReleasesAdmin(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	list, total, err := model.ListContactReleases(page, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": list, "total": total, "page": page, "page_size": size})
}

func GetContactReleaseAdmin(c *gin.Context) {
	rev, err := strconv.ParseInt(c.Param("revision"), 10, 64)
	if err != nil || rev <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	rel, err := model.GetContactRelease(rev)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Release not found"))
		return
	}
	common.ApiSuccess(c, rel)
}

// GetContactHealth GET /api/apiduo/admin/contact-setting/health
func GetContactHealth(c *gin.Context) {
	draft := model.GetDraftContactTree()
	pub := model.GetPublishedPublicForSite(contact_setting.MainSiteKey)
	checks := []gin.H{}
	addCheck := func(name string, ok bool, detail string) {
		status := "ok"
		if !ok {
			status = "warn"
		}
		checks = append(checks, gin.H{"name": name, "status": status, "detail": detail})
	}

	// 1. 主站当前是否启用且已发布
	addCheck("Main site published and enabled", pub.Enabled, fmt.Sprintf("Published revision=%d, enabled=%v", contactPublishedRevision(c), pub.Enabled))

	// 2. 群码类型健康检查（temp7d 警告）
	tempCount := 0
	liveCount := 0
	ovCount := 0
	for sk, layer := range draft.Sites {
		_ = sk
		ovCount += len(layer.Sections)
	}
	for _, layer := range draft.Profiles {
		for _, s := range layer.Sections {
			if s == nil {
				continue
			}
			for _, it := range s.Items {
				if it.Type == "wecom_group" {
					if qt, _ := it.Fields["qr_type"].(string); qt == "temp7d" {
						tempCount++
					} else {
						liveCount++
					}
				}
			}
		}
	}
	addCheck("WeCom group QR codes", tempCount == 0, fmt.Sprintf("%d live-code items, %d standard 7-day codes (standard codes expire every 7 days)", liveCount, tempCount))

	// 3. Webhook 仅配置在企业微信官方域名（SanitizeLayer 已强制校验）
	r := draft.Resolve(contact_setting.MainSiteKey, "")
	hookOK := true
	if r.Inquiries.WecomWebhook != "" {
		hookOK = strings.HasPrefix(r.Inquiries.WecomWebhook, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send")
	}
	addCheck("Notification webhook domain", hookOK, "Webhook only allows official https://qyapi.weixin.qq.com host; stripped from public responses")

	// 4. 白名单开放范围
	addCheck("Rollout scope", contact_setting.IsRolledOutSite(contact_setting.MainSiteKey) && len(contact_setting.RolloutSiteKeys) == 1,
		fmt.Sprintf("Rolled out site_keys: %v (main only in phase 1)", contact_setting.RolloutSiteKeys))

	common.ApiSuccess(c, gin.H{"healthy": true, "checks": checks})
}

// GetContactSchema GET /api/apiduo/admin/contact-setting/schema 或 /guide
func GetContactGuide(c *gin.Context) {
	common.ApiSuccess(c, gin.H{
		"description": "Contact & support configuration managed with 3-layer inheritance (global -> profile -> site_key override). Phase 1 serves main site only.",
		"scopes": gin.H{
			"read":  "contact:read",
			"write": "contact:write",
		},
		"endpoints": []string{
			"GET /api/apiduo/contact (public, Published only, main site gated by Host)",
			"POST /api/apiduo/contact-inquiries (public, Turnstile + IP rate limit + client_token idempotency)",
			"GET /api/apiduo/admin/contact-setting",
			"PUT /api/apiduo/admin/contact-setting/draft (expected_published_revision, base_draft_json)",
			"POST /api/apiduo/admin/contact-setting/preview",
			"POST /api/apiduo/admin/contact-setting/publish (expected_revision + note -> 409 on conflict)",
			"POST /api/apiduo/admin/contact-setting/rollback (target_revision + expected_revision -> new immutable release)",
			"GET /api/apiduo/admin/contact-setting/releases",
			"GET /api/apiduo/admin/contact-setting/releases/:revision",
			"GET /api/apiduo/admin/contact-setting/health",
			"GET /api/apiduo/admin/contact-setting/guide",
			"GET /api/apiduo/admin/contact-inquiries",
			"PATCH /api/apiduo/admin/contact-inquiries/:id",
		},
		"inheritance_rules": []string{
			"Layer order: global -> profiles[profile_key] -> sites[site_key]",
			"Top-level fields merge per-field; the last layer that sets a field wins",
			"Sections merge by section.id as an atomic unit: site override replaces the WHOLE section (no item residue)",
			"A section mapped to null in an override layer hides that inherited section",
			"site override Order controls ordering of site-added sections",
		},
		"rollout": gin.H{
			"site_keys_served_publicly": contact_setting.RolloutSiteKeys,
			"host_resolution":           "Only ServerAddress host and loopback (localhost/127.0.0.1/::1) resolve to main; BrandSite hosts resolve to their BrandSiteKey; all other hosts resolve to their normalized hostname (not rolled out in phase 1)",
		},
		"channel_types": contact_setting.ChannelTypes(),
		"profiles":      contact_setting.Profiles(),
	})
}

// ── 商务需求收件箱管理接口（Root 会话 / PAT scope） ─────────────────────

func ListContactInquiriesAdmin(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && status != "all" && !model.ValidInquiryStatus(status) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters: invalid status"))
		return
	}
	list, total, err := model.ListBizInquiries(status, strings.TrimSpace(c.Query("site_key")), strings.TrimSpace(c.Query("assignee")), page, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": list, "total": total, "page": page, "page_size": size})
}

func UpdateContactInquiryAdmin(c *gin.Context) {
	id64, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id64 == 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	var req struct {
		Status   string `json:"status"`
		Assignee string `json:"assignee"`
		Note     string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	req.Status = strings.TrimSpace(req.Status)
	if req.Status != "" && !model.ValidInquiryStatus(req.Status) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters: invalid status"), gin.H{"code": "INVALID_STATUS"})
		return
	}
	updated, err := model.UpdateBizInquiry(uint(id64), req.Status, strings.TrimSpace(req.Assignee), strings.TrimSpace(req.Note), contactOperatorLabel(c))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || strings.Contains(err.Error(), "record not found") {
			common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Inquiry not found"))
			return
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	common.ApiSuccess(c, updated)
}
