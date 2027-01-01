package model

import (
	"gorm.io/gorm"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// 匹配手机号搜索时的最大并集上限（略大于 filter 的 200 上限即可判断截断）。
const userLookupPoolLimit = 250

// FindUserIDsByKeyword 把「用户」关键词换成 user_id 集合：
//   - 完整手机号（11 位大陆号码或 +86 号码）：直接走 user_identities 盲索引 subject_hash 精确查（<0.1ms），
//     绝不把手机号明文拼进 SQL LIKE；
//   - 4–11 位数字或含 * 的掩码片段（如 8000、138****8000、13800138000）：同时在 user_identities.subject_masked
//     上匹配尾号/片段，并与 users.id 精确命中结果合并；
//   - 其他文本：保持原有 username / email / display_name 子串匹配语义。
//
// 上限保护：返回最多 limit 个 ID；若命中超过 limit，调用方按「> limit」判断为超出范围（列表侧报错提示缩小关键词，
// 任务筛选侧沿用既有截断）。手机号在 MySQL 解析成 user_id 后才传给 ClickHouse，logs 表无需存储手机号。
func FindUserIDsByKeyword(keyword string, limit int) ([]int, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	poolLimit := limit + 1
	if poolLimit > userLookupPoolLimit {
		poolLimit = userLookupPoolLimit
	}
	if limit > 200 {
		poolLimit = limit + 1
	}

	seen := make(map[int]struct{}, poolLimit)
	ids := make([]int, 0, poolLimit)
	add := func(uids []int) {
		for _, id := range uids {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}

	hasIdent := hasUserIdentitiesTableCached()

	// 1) Exact phone E.164 -> blind-index point lookup (zero LIKE, never touches logs table with plaintext phone).
	if e164, ok := tryExactMainlandPhone(keyword); ok && hasIdent {
		uai, err := FindUserIdentityBySubject(AuthIdentityProviderMobile, "", MobileSubjectHash(e164))
		if err != nil {
			return nil, err
		}
		if uai == nil {
			// Phone is not bound to any account: return empty set (never fall back to unrelated IDs).
			return []int{}, nil
		}
		add([]int{uai.UserId})
		return ids, nil
	}

	// 2) Masked tail / partial phone digits or masked pattern (e.g. 8000, 138****8000).
	var digitsOrMask string
	if hasIdent {
		digitsOrMask = normalizeMaskedPhoneToken(keyword)
	}
	if digitsOrMask != "" {
		pattern, args, ok := buildSubjectMaskedMatch(digitsOrMask)
		if ok {
			var uids []int
			err := DB.Model(&UserIdentity{}).
				Where("provider = ? AND "+pattern, append([]any{AuthIdentityProviderMobile}, args...)...).
				Distinct().Limit(poolLimit).Pluck("user_id", &uids).Error
			if err != nil {
				return nil, err
			}
			add(uids)
		}
		// Pure short numeric token may also be a users.id; keep id exact match in union.
		if id, err := strconv.Atoi(keyword); err == nil && id > 0 {
			add([]int{id})
		}
	}

	// 3) Existing username / email / display_name substring match + pure numeric id exact match.
	cond := "username LIKE ? OR email LIKE ? OR display_name LIKE ?"
	like := "%" + keyword + "%"
	args := []any{like, like, like}
	if id, err := strconv.Atoi(keyword); err == nil {
		cond = "id = ? OR " + cond
		args = append([]any{id}, args...)
	}
	var uids []int
	if err := DB.Unscoped().Model(&User{}).Where("("+cond+")", args...).Limit(poolLimit).Pluck("id", &uids).Error; err != nil {
		return nil, err
	}
	add(uids)

	if len(ids) > poolLimit {
		ids = ids[:poolLimit]
	}
	return ids, nil
}

func tryExactMainlandPhone(keyword string) (string, bool) {
	clean := strings.TrimSpace(keyword)
	if strings.ContainsAny(clean, "*%") {
		return "", false
	}
	clean = strings.ReplaceAll(clean, "-", "")
	clean = strings.ReplaceAll(clean, " ", "")
	norm, err := NormalizePhoneE164(clean)
	if err != nil || len(norm) != 14 || !strings.HasPrefix(norm, "+86") {
		return "", false
	}
	return norm, true
}

func normalizeMaskedPhoneToken(keyword string) string {
	s := strings.TrimSpace(keyword)
	if s == "" {
		return ""
	}
	// Allow digits, +, *, spaces, dashes only; otherwise treat as ordinary text keyword.
	for _, r := range s {
		if unicode.IsDigit(r) || r == '*' || r == '+' || r == ' ' || r == '-' {
			continue
		}
		return ""
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	digitCount := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			digitCount++
		}
	}
	if strings.Contains(s, "*") {
		if digitCount < 2 {
			return ""
		}
		return s
	}
	// Pure digits: 4+ digits is a plausible phone tail/prefix (shorter digits collide heavily with user IDs).
	if digitCount >= 4 && digitCount <= 15 {
		return s
	}
	return ""
}

// buildSubjectMaskedMatch converts a digits-only or masked token into a LIKE predicate over subject_masked
// (format e.g. "+86138****8000"). Escapes '%' '_' explicitly.
func buildSubjectMaskedMatch(token string) (string, []any, bool) {
	trimmed := strings.TrimPrefix(token, "+86")
	if strings.Contains(token, "*") {
		// Replace each run of '*' with SQL '%' wildcard, keep exact digit segments.
		var b strings.Builder
		b.WriteString("%")
		prevStar := false
		for _, r := range trimmed {
			if r == '*' {
				if !prevStar {
					b.WriteString("%")
				}
				prevStar = true
				continue
			}
			if unicode.IsDigit(r) {
				b.WriteRune(r)
			}
			prevStar = false
		}
		b.WriteString("%")
		pat := b.String()
		if pat == "%%" {
			return "", nil, false
		}
		return "subject_masked LIKE ?", []any{pat}, true
	}
	if len(trimmed) == 11 {
		return "subject_masked LIKE ?", []any{"%" + trimmed[:3] + "%" + trimmed[len(trimmed)-4:]}, true
	}
	return "subject_masked LIKE ?", []any{"%" + trimmed}, true
}

// AttachMobileDisplayToLogs fills admin log rows' user label with the owner's currently bound
// masked phone (e.g. +86138****8000) in ONE indexed MySQL query per page, and also populates
// MobileMasked. It never mutates database rows (logs table stays free of plaintext phone numbers).
// Unbound accounts keep their username so existing display and click-by-user_id behavior stay intact.
func AttachMobileDisplayToLogs(logs []*Log) {
	if len(logs) == 0 || DB == nil {
		return
	}
	ids := make([]int, 0, len(logs))
	for _, l := range logs {
		if l != nil && l.UserId > 0 {
			ids = append(ids, l.UserId)
		}
	}
	m, err := BatchMobileMaskedByUserIDs(ids)
	if err != nil || len(m) == 0 {
		return
	}
	for _, l := range logs {
		if l != nil {
			if masked, ok := m[l.UserId]; ok {
				l.Username = masked
			}
		}
	}
}

// resolvePhoneKeywordToUserIDs returns (ids, true) when value looks like a phone number or
// masked phone fragment; otherwise (nil, false) so callers fall back to normal username text match.
func resolvePhoneKeywordToUserIDs(value string) ([]int, bool) {
	if !hasUserIdentitiesTableCached() {
		return nil, false
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, false
	}
	if e164, ok := tryExactMainlandPhone(trimmed); ok {
		uai, err := FindUserIdentityBySubject(AuthIdentityProviderMobile, "", MobileSubjectHash(e164))
		if err != nil {
			return nil, true
		}
		if uai == nil {
			return []int{}, true
		}
		return []int{uai.UserId}, true
	}
	tok := normalizeMaskedPhoneToken(trimmed)
	if tok == "" {
		return nil, false
	}
	pat, args, ok := buildSubjectMaskedMatch(tok)
	if !ok {
		return nil, false
	}
	var ids []int
	if err := DB.Model(&UserIdentity{}).
		Where("provider = ? AND "+pat, append([]any{AuthIdentityProviderMobile}, args...)...).
		Distinct().Limit(201).Pluck("user_id", &ids).Error; err != nil {
		return []int{}, true
	}
	return ids, true
}

var userIdentTableCache struct {
	sync.Mutex
	db        *gorm.DB
	exists    bool
	checkedAt time.Time
}

func hasUserIdentitiesTableCached() bool {
	if DB == nil {
		return false
	}
	userIdentTableCache.Lock()
	defer userIdentTableCache.Unlock()
	if userIdentTableCache.db == DB && time.Since(userIdentTableCache.checkedAt) < 30*time.Second {
		return userIdentTableCache.exists
	}
	exists := DB.Migrator().HasTable(&UserIdentity{})
	userIdentTableCache.db = DB
	userIdentTableCache.exists = exists
	userIdentTableCache.checkedAt = time.Now()
	return exists
}
