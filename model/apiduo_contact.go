// APIDUO:contact-support: own model file (no upstream struct edits).
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/contact_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ContactDraftOptionKey     = "contact_setting.draft"
	ContactPublishedOptionKey = "contact_setting.published"
)

var (
	ErrContactRevisionConflict = errors.New("contact configuration revision conflict")
	ErrContactReleaseNotFound  = errors.New("contact release version not found")
	ErrInquiryNotFound         = errors.New("business inquiry not found")
)

// ContactRevisionConflictError 409 冲突详情（供 API 返回 current_revision）。
type ContactRevisionConflictError struct {
	Expected int64
	Current  int64
}

func (e *ContactRevisionConflictError) Error() string {
	return fmt.Sprintf("expected_revision %d does not match current revision %d", e.Expected, e.Current)
}

// ContactDraftConflictError 草稿并发冲突（两位管理员基于同一草稿编辑，后保存者收到 409）。
type ContactDraftConflictError struct{}

func (e *ContactDraftConflictError) Error() string {
	return "contact draft has been modified by another session; reload the latest draft before saving"
}

// ContactRelease 不可变发布快照：回滚 = 复制旧快照生成新 revision，绝不 UPDATE/DELETE 历史。
type ContactRelease struct {
	Revision int64 `json:"revision" gorm:"primaryKey;autoIncrement:false"`
	// TreeJSON is omitted in list responses (ListContactReleases selects metadata columns only)
	// and included in single-release detail responses so callers can inspect historical snapshots.
	TreeJSON    string    `json:"tree_json,omitempty" gorm:"type:text"`
	Note        string    `json:"note" gorm:"type:varchar(255)"`
	Operator    string    `json:"operator" gorm:"type:varchar(64)"`
	PublishedAt int64     `json:"published_at" gorm:"index"`
	CreatedAt   time.Time `json:"-"`
}

// ContactPublishedEnvelope 存进 options 的已发布信封。
type ContactPublishedEnvelope struct {
	Revision    int64                `json:"revision"`
	Note        string               `json:"note"`
	Operator    string               `json:"operator"`
	PublishedAt int64                `json:"published_at"`
	Tree        contact_setting.Tree `json:"tree"`
}

// BizInquiry 商务需求单（含客户联系方式，属 PII，只允许具备权限的后台角色/PAT 读取）。
type BizInquiry struct {
	ID           uint      `json:"id" gorm:"primaryKey;autoIncrement"`
	TicketNo     string    `json:"ticket_no" gorm:"type:varchar(64);uniqueIndex"`
	ClientToken  string    `json:"-" gorm:"type:varchar(80);uniqueIndex"` // 幂等键，绝不外露给列表非必要字段
	SiteKey      string    `json:"site_key" gorm:"type:varchar(80);index"`
	InquiryType  string    `json:"inquiry_type" gorm:"type:varchar(64)"`
	Company      string    `json:"company" gorm:"type:varchar(160)"`
	ContactName  string    `json:"contact_name" gorm:"type:varchar(80)"`
	ContactWay   string    `json:"contact_way" gorm:"type:varchar(160)"`
	Scale        string    `json:"scale" gorm:"type:varchar(80)"`
	Description  string    `json:"description" gorm:"type:text"`
	Status       string    `json:"status" gorm:"type:varchar(24);index"` // new | contacted | negotiating | won | closed
	Assignee     string    `json:"assignee" gorm:"type:varchar(64)"`
	NotesJSON    string    `json:"-" gorm:"type:text"`
	IPHash       string    `json:"-" gorm:"type:varchar(64);index"` // 仅存哈希，防明文 IP 隐私泄漏
	OperatorNote string    `json:"-" gorm:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	Notes []BizInquiryNote `json:"notes" gorm:"-"`
}

type BizInquiryNote struct {
	At   string `json:"at"`
	By   string `json:"by"`
	Text string `json:"text"`
}

// AfterFind 解析备注数组（失败给空数组，避免 nil 前端异常）。
func (b *BizInquiry) AfterFind(_ *gorm.DB) error {
	b.Notes = []BizInquiryNote{}
	if strings.TrimSpace(b.NotesJSON) != "" {
		_ = json.Unmarshal([]byte(b.NotesJSON), &b.Notes)
	}
	return nil
}

func (b *BizInquiry) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(b.NotesJSON) == "" {
		b.NotesJSON = "[]"
	}
	if b.Status == "" {
		b.Status = "new"
	}
	return nil
}

// EnsureContactTables 由 model/main.go 的 migrateDB 调用（AutoMigrate 三库兼容）。
func EnsureContactTables(db *gorm.DB) error {
	return db.AutoMigrate(&ContactRelease{}, &BizInquiry{})
}

// ── 读路径（内存缓存 + 与 common.OptionMap 同步，跨实例靠 MutateOption bump sync topic） ──

var (
	contactCacheMu      sync.RWMutex
	contactCachedRawPub string
	contactCachedEnv    *ContactPublishedEnvelope
	contactCachedRawDrf string
	contactCachedDraft  *contact_setting.Tree
)

func readOptionMapValue(key string) string {
	common.OptionMapRWMutex.RLock()
	v := common.OptionMap[key]
	common.OptionMapRWMutex.RUnlock()
	return v
}

// GetPublishedContactEnvelope 读取当前线上已发布快照（本机缓存 + OptionMap 一致性校验）。
// 若从未发布过（首次部署），返回 nil（前台看到 Enabled=false，不会展示默认占位联系方式）。
func GetPublishedContactEnvelope() *ContactPublishedEnvelope {
	raw := readOptionMapValue(ContactPublishedOptionKey)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	contactCacheMu.RLock()
	if contactCachedEnv != nil && contactCachedRawPub == raw {
		env := contactCachedEnv
		contactCacheMu.RUnlock()
		return env
	}
	contactCacheMu.RUnlock()

	var env ContactPublishedEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		common.SysError(common.LogText("invalid published contact snapshot in options: %v", err))
		return nil
	}
	// 反序列化后跑一遍规范化，防止历史或外部直接写入 options 的脏数据未经白名单
	cleanTree, err := contact_setting.ParseTree(rawOfTree(env.Tree))
	if err == nil {
		env.Tree = cleanTree
	}
	contactCacheMu.Lock()
	contactCachedRawPub = raw
	cp := env
	contactCachedEnv = &cp
	contactCacheMu.Unlock()
	return &env
}

func rawOfTree(t contact_setting.Tree) string {
	b, _ := json.Marshal(t)
	return string(b)
}

// GetPublishedPublicForSite 前台公开读取入口：内存快照 + 时间窗 + 主站开放闸门。
func GetPublishedPublicForSite(siteKey string) contact_setting.PublicConfig {
	env := GetPublishedContactEnvelope()
	if env == nil {
		return contact_setting.PublicConfig{
			Enabled: false, SiteKey: contact_setting.NormalizeSiteKey(siteKey),
			RolledOut: contact_setting.IsRolledOutSite(siteKey), Placements: contact_setting.Placements{}, Sections: []contact_setting.Section{},
		}
	}
	return env.Tree.BuildPublic(siteKey, "", time.Now())
}

// GetDraftContactTree 读取草稿树（没有草稿时返回默认树 DefaultTree，便于管理员首次打开配置中心）。
func GetDraftContactTree() contact_setting.Tree {
	raw := readOptionMapValue(ContactDraftOptionKey)
	if strings.TrimSpace(raw) == "" {
		return contact_setting.DefaultTree()
	}
	contactCacheMu.RLock()
	if contactCachedDraft != nil && contactCachedRawDrf == raw {
		t := *contactCachedDraft
		contactCacheMu.RUnlock()
		return t
	}
	contactCacheMu.RUnlock()

	t, err := contact_setting.ParseTree(raw)
	if err != nil {
		common.SysError(common.LogText("invalid contact draft JSON in options: %v", err))
		return contact_setting.DefaultTree()
	}
	contactCacheMu.Lock()
	contactCachedRawDrf = raw
	cp := t
	contactCachedDraft = &cp
	contactCacheMu.Unlock()
	return t
}

func ResetContactCacheForTest() {
	contactCacheMu.Lock()
	contactCachedRawPub, contactCachedEnv, contactCachedRawDrf, contactCachedDraft = "", nil, "", nil
	contactCacheMu.Unlock()
}

// ── 写路径 ───────────────────────────────────────────────────────────

// SaveContactDraft 写草稿，校验 expected_revision 为「当前线上 published revision」基线 + draft_base_revision 由调用方传入。
// 为防止两个管理员同时编辑草稿互相覆盖，草稿本身使用独立基线校验：expected_draft_hash 或乐观 revision 见 SaveDraftVersioned。
func SaveContactDraft(tree contact_setting.Tree) (string, error) {
	norm, err := contact_setting.ParseTree(rawOfTree(tree))
	if err != nil {
		return "", err
	}
	encoded := rawOfTree(norm)
	_, err = MutateOption(ContactDraftOptionKey, func(string) (string, error) {
		return encoded, nil
	})
	return encoded, err
}

// MutateContactDraft 串行读-改-写草稿（带强制并发基线检查）。baseRaw 为调用方读取草稿时拿到的原始 JSON。
// 乐观锁规则：
//   - 若 options 中已有草稿（current 非空）：baseRaw 必须非空、可解析且与 current 规范化后一致，否则一律返回 409 ContactDraftConflictError。
//     禁止空串或非法 JSON 绕过并发检查覆盖他人草稿。
//   - 若 options 中尚无草稿（首次写入）：baseRaw 为空、可解析为空 Tree，或与 DefaultTree 规范化后一致时均视为基线匹配。
func MutateContactDraft(baseRaw string, mutate func(cur contact_setting.Tree) (contact_setting.Tree, error)) (string, error) {
	var nextRaw string
	trimmedBase := strings.TrimSpace(baseRaw)
	_, err := MutateOption(ContactDraftOptionKey, func(current string) (string, error) {
		curTree, err := contact_setting.ParseTree(current)
		if err != nil {
			curTree = contact_setting.DefaultTree()
		}
		normCurrent := rawOfTree(curTree)
		hasStoredDraft := strings.TrimSpace(current) != ""

		baseMatches := false
		if trimmedBase != "" {
			if baseTree, bErr := contact_setting.ParseTree(trimmedBase); bErr == nil {
				normBase := rawOfTree(baseTree)
				if normBase == normCurrent {
					baseMatches = true
				} else if !hasStoredDraft {
					// 首次落库前允许以默认树作为基线
					defNorm := rawOfTree(contact_setting.DefaultTree())
					if normBase == defNorm && normCurrent == defNorm {
						baseMatches = true
					}
				}
			}
		} else if !hasStoredDraft {
			baseMatches = true
		}
		if !baseMatches {
			return "", &ContactDraftConflictError{}
		}

		nextTree, err := mutate(curTree)
		if err != nil {
			return "", err
		}
		nextRaw = rawOfTree(nextTree)
		if hasStoredDraft && rawOfTree(curTree) == nextRaw {
			return current, nil
		}
		return nextRaw, nil
	})
	if err != nil {
		return "", err
	}
	// MutateOption 在值未变化（current=="" 且写默认）时也会写入非空 JSON，确保 OptionMap 已更新
	_ = updateOptionMap(ContactDraftOptionKey, nextRaw)
	return nextRaw, nil
}

// PublishContactDraft 原子发布：同一事务里锁 published 行 → 校验 expected_revision → 写 contact_releases → 写 options → bump sync topic。
// 不会出现「快照表写了但 options 没写」或反向不一致。
func PublishContactDraft(expectedRevision int64, note, operator string, snapshotTree *contact_setting.Tree) (*ContactPublishedEnvelope, error) {
	draft := GetDraftContactTree()
	if snapshotTree != nil {
		draft = *snapshotTree
	}
	norm, err := contact_setting.ParseTree(rawOfTree(draft))
	if err != nil {
		return nil, err
	}

	note = strings.TrimSpace(note)
	if note == "" {
		return nil, errors.New("release note is required")
	}
	if len([]rune(note)) > 200 {
		return nil, errors.New("release note must be <= 200 characters")
	}
	operator = strings.TrimSpace(operator)
	if operator == "" {
		operator = "root"
	}
	if len([]rune(operator)) > 64 {
		operator = operator[:64]
	}

	var result *ContactPublishedEnvelope
	now := time.Now().Unix()

	err = DB.Transaction(func(tx *gorm.DB) error {
		var row Option
		err := lockForUpdate(tx).Where(&Option{Key: ContactPublishedOptionKey}).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: ContactPublishedOptionKey, Value: ""}).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).Where(&Option{Key: ContactPublishedOptionKey}).First(&row).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}

		var currentRev int64 = 1
		if strings.TrimSpace(row.Value) != "" {
			var curEnv ContactPublishedEnvelope
			if err := json.Unmarshal([]byte(row.Value), &curEnv); err == nil && curEnv.Revision > 0 {
				currentRev = curEnv.Revision + 1
			}
			var curEnvCheck ContactPublishedEnvelope
			if err := json.Unmarshal([]byte(row.Value), &curEnvCheck); err == nil && curEnvCheck.Revision != expectedRevision {
				return &ContactRevisionConflictError{Expected: expectedRevision, Current: curEnvCheck.Revision}
			}
		} else if expectedRevision != 0 {
			return &ContactRevisionConflictError{Expected: expectedRevision, Current: 0}
		}

		env := ContactPublishedEnvelope{
			Revision: currentRev, Note: note, Operator: operator, PublishedAt: now, Tree: norm,
		}
		envJSON, _ := json.Marshal(env)
		treeJSON := rawOfTree(norm)

		rel := ContactRelease{
			Revision: env.Revision, TreeJSON: treeJSON, Note: note, Operator: operator, PublishedAt: now, CreatedAt: time.Now(),
		}
		if err := tx.Create(&rel).Error; err != nil {
			return err
		}
		if err := tx.Model(&Option{}).Where(&Option{Key: ContactPublishedOptionKey}).Update("value", string(envJSON)).Error; err != nil {
			return err
		}
		if err := bumpSyncTopic(tx, SyncTopicOptions); err != nil {
			common.SysError(common.LogText("failed to bump sync topic for contact publish: %v", err))
		}
		cp := env
		result = &cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := updateOptionMap(ContactPublishedOptionKey, mustMarshalJSON(*result)); err != nil {
		return nil, err
	}
	// 发布后同步刷新草稿为已发布内容，消除「已发布后草稿仍显示未发布改动」的错觉
	_, _ = MutateOption(ContactDraftOptionKey, func(string) (string, error) {
		return rawOfTree(result.Tree), nil
	})
	return result, nil
}

// RollbackContactToRevision 读取历史不可变快照，生成新版本号发布（不改历史行）。
func RollbackContactToRevision(targetRevision int64, expectedRevision int64, operator string) (*ContactPublishedEnvelope, error) {
	var rel ContactRelease
	if err := DB.Where(&ContactRelease{Revision: targetRevision}).First(&rel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContactReleaseNotFound
		}
		return nil, err
	}
	tree, err := contact_setting.ParseTree(rel.TreeJSON)
	if err != nil {
		return nil, fmt.Errorf("stored release %d is corrupted: %w", targetRevision, err)
	}
	note := fmt.Sprintf("Rollback to v%d (content restored as new version)", targetRevision)
	return PublishContactDraft(expectedRevision, note, operator, &tree)
}

// ListContactReleases 分页返回历史版本元数据（默认不带完整 tree，节省流量；单条详情再取）。
func ListContactReleases(page, pageSize int) ([]ContactRelease, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	var total int64
	if err := DB.Model(&ContactRelease{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []ContactRelease
	err := DB.Select("revision", "note", "operator", "published_at", "created_at").
		Order("revision DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error
	return list, total, err
}

func GetContactRelease(revision int64) (*ContactRelease, error) {
	var rel ContactRelease
	if err := DB.Where(&ContactRelease{Revision: revision}).First(&rel).Error; err != nil {
		return nil, err
	}
	return &rel, nil
}

func mustMarshalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ── 商务需求单（写入幂等 + 事务更新） ──────────────────────────────────

var validInquiryStatuses = map[string]bool{
	"new": true, "contacted": true, "negotiating": true, "won": true, "closed": true,
}

func ValidInquiryStatus(s string) bool { return validInquiryStatuses[s] }

// CreateInquiryIdempotent 按 client_token 唯一索引去重：并发或前端重试同一次提交返回原单，不重复建单也不重复推送。
// 返回 (inquiry, createdNew, err)。
func CreateInquiryIdempotent(in *BizInquiry) (*BizInquiry, bool, error) {
	if strings.TrimSpace(in.ClientToken) == "" {
		return nil, false, errors.New("client_token is required")
	}
	// 先用唯一索引直插；冲突时查原单（兼容 MySQL 1062 / PG 23505 / SQLite UNIQUE 三库）
	if err := DB.Create(in).Error; err != nil {
		existing, findErr := findInquiryByToken(in.ClientToken)
		if findErr == nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	cp := *in
	_ = cp.AfterFind(DB)
	return &cp, true, nil
}

func findInquiryByToken(token string) (*BizInquiry, error) {
	var in BizInquiry
	if err := DB.Where(&BizInquiry{ClientToken: token}).First(&in).Error; err != nil {
		return nil, err
	}
	return &in, nil
}

// FindInquiryByClientToken 按幂等键查找已受理的需求单（供提交接口在限流前做幂等短路，避免重试被 429 误伤）。
func FindInquiryByClientToken(token string) (*BizInquiry, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrInquiryNotFound
	}
	in, err := findInquiryByToken(token)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInquiryNotFound
		}
		return nil, err
	}
	return in, nil
}

func CountRecentInquiriesByIPHash(ipHash string, since time.Time) (int64, error) {
	var n int64
	err := DB.Model(&BizInquiry{}).Where("ip_hash = ? AND created_at >= ?", ipHash, since).Count(&n).Error
	return n, err
}

func ListBizInquiries(status, siteKey, assignee string, page, pageSize int) ([]BizInquiry, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q := DB.Model(&BizInquiry{})
	if status != "" && status != "all" {
		q = q.Where("status = ?", status)
	}
	if siteKey != "" {
		q = q.Where("site_key = ?", contact_setting.NormalizeSiteKey(siteKey))
	}
	if assignee != "" {
		q = q.Where("assignee = ?", assignee)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []BizInquiry
	err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error
	return list, total, err
}

// UpdateBizInquiry 在事务内行锁更新状态/指派/备注，备注历史追加不覆盖。
func UpdateBizInquiry(id uint, status, assignee, noteText, operator string) (*BizInquiry, error) {
	var updated BizInquiry
	err := DB.Transaction(func(tx *gorm.DB) error {
		var cur BizInquiry
		if err := lockForUpdate(tx).Where("id = ?", id).First(&cur).Error; err != nil {
			return err
		}
		updates := map[string]any{"updated_at": time.Now()}
		if status != "" {
			if !validInquiryStatuses[status] {
				return errors.New("invalid inquiry status")
			}
			updates["status"] = status
		}
		if assignee != "" {
			if len([]rune(assignee)) > 64 {
				return errors.New("assignee too long")
			}
			updates["assignee"] = assignee
		}
		if noteText != "" {
			trimmed := strings.TrimSpace(noteText)
			if len([]rune(trimmed)) > 1000 {
				return errors.New("note too long (max 1000 chars)")
			}
			var notes []BizInquiryNote
			_ = json.Unmarshal([]byte(cur.NotesJSON), &notes)
			by := operator
			if len(notes) < 200 {
				notes = append(notes, BizInquiryNote{At: time.Now().Format("2006-01-02 15:04:05"), By: by, Text: trimmed})
			}
			nb, _ := json.Marshal(notes)
			updates["notes_json"] = string(nb)
		}
		if err := tx.Model(&BizInquiry{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).First(&updated).Error
	})
	return &updated, err
}
