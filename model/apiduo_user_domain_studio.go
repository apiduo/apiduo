package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"unicode/utf8"
)

// Studio 多站外部账本 Provider（对接 apiduo-studio BFF MySQL）。
//
// 启用方式（全部通过环境变量配置，不在 options 表或任何代码里存凭据）：
//   - APIDUO_STUDIO_DB_DSN：外部 Studio BFF 数据库 DSN，留空则完全不启用、不建任何表、不发任何连接。
//   - APIDUO_STUDIO_SITES：可选 JSON 数组 [{site_id, name, icon, unit_code}] 固定站点展示顺序与图标；
//     未配置时读取 sites 表（排除 offline）。
//   - APIDUO_STUDIO_IDENTITY_REALMS：可选，逗号分隔的账号域白名单，默认 "default"。
//   - APIDUO_STUDIO_USER_ID_COLUMN：可选，关联列名。默认 external_id（严格等于 apiduo users.id 字符串）；
//     只有当你确认 Studio users 表与 apiduo users 表共用同一自增 ID 时才显式设为 "id"。
//   - APIDUO_STUDIO_ENABLE_COMPENSATION：默认 false。设为 "true" 才开放「客服补偿」写动作。

type studioSiteConfig struct {
	SiteID   string `json:"site_id"`
	Name     string `json:"name"`
	Icon     string `json:"icon"`
	UnitCode string `json:"unit_code,omitempty"`
	Order    int    `json:"order,omitempty"`
	Kind     string `json:"site_kind,omitempty"` // aggregator / vertical
}

type studioProviderState struct {
	mu          sync.Mutex
	db          *gorm.DB
	dsn         string
	cfgRaw      string
	realmRaw    string
	idColumn    string
	sites       []studioSiteConfig
	sitesLoaded time.Time
	// 熔断：外部库连续查询失败时，在冷却窗口内不再发起慢查询，避免拖慢用户管理列表。
	lastFailureAt   time.Time
	consecutiveFail int
	// 最近一次成功的目录缓存（外部 sites 查询短时抖动时降级复用）
	lastGoodSites []studioSiteConfig
}

var studioExt = &studioProviderState{idColumn: "external_id"}

func (s *studioProviderState) getDB() (*gorm.DB, error) {
	rawDSN := strings.TrimSpace(os.Getenv("APIDUO_STUDIO_DB_DSN"))
	if rawDSN == "" {
		return nil, errors.New("studio datasource not configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// 缓存键使用「原始环境变量 DSN」比对，避免追加参数后字符串不等导致每次请求重建连接池。
	if s.db != nil && s.dsn == rawDSN {
		return s.db, nil
	}

	dsn := rawDSN
	// 必须确保 UTF-8 全字符集（含中文站点名与 detail_json 中文备注），否则未显式写 charset 的 DSN 在 MySQL 下按 latin1 读写导致乱码/报错。
	if !strings.Contains(dsn, "charset=") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "charset=utf8mb4"
	}
	if !strings.Contains(dsn, "parseTime=") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "parseTime=true"
	}
	if !strings.Contains(dsn, "timeout=") {
		sep := "&"
		if !strings.Contains(dsn, "?") {
			sep = "?"
		}
		dsn += sep + "timeout=3s&readTimeout=4s&writeTimeout=4s"
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
		// 外部账本库绝不由 apiduo 执行任何迁移或建表。
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		return nil, err
	}
	sdb, err := db.DB()
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(12)
	sdb.SetMaxIdleConns(4)
	sdb.SetConnMaxLifetime(3 * time.Minute)

	// 若 DSN 热变更，旧池先换出、延迟关闭：database/sql 的 Close 会等待进行中的查询结束后再回收空闲连接，
	// 既不中断其它并发请求正在执行的查询，也避免每次改配置都永久泄漏一个连接池。
	var oldDB *gorm.DB
	if s.db != nil && s.dsn != rawDSN {
		oldDB = s.db
	}
	s.dsn = rawDSN
	s.db = db
	s.sitesLoaded = time.Time{}
	if oldDB != nil {
		if oldSQLDB, dbErr := oldDB.DB(); dbErr == nil {
			go func() {
				time.Sleep(30 * time.Second)
				_ = oldSQLDB.Close()
			}()
		}
	}
	return db, nil
}

func (s *studioProviderState) configFor(cfg studioSiteConfig) studioSiteConfig {
	if cfg.Icon == "" {
		cfg.Icon = defaultIconForSite(cfg.SiteID, cfg.Kind)
	}
	if cfg.Name == "" {
		cfg.Name = cfg.SiteID
	}
	return cfg
}

func defaultIconForSite(siteID, kind string) string {
	if kind == "aggregator" || strings.Contains(siteID, "hub") {
		return "sparkles"
	}
	switch {
	case strings.Contains(siteID, "img"), strings.Contains(siteID, "image"):
		return "image"
	case strings.Contains(siteID, "vid"), strings.Contains(siteID, "video"):
		return "video"
	case strings.Contains(siteID, "canvas"):
		return "box"
	case strings.Contains(siteID, "audio"), strings.Contains(siteID, "music"):
		return "music"
	default:
		return "globe"
	}
}

func (s *studioProviderState) idCol() string {
	col := strings.TrimSpace(os.Getenv("APIDUO_STUDIO_USER_ID_COLUMN"))
	if col == "" || col == "external_id" {
		return "external_id"
	}
	if col == "id" {
		return "id"
	}
	return "external_id"
}

func (s *studioProviderState) realms() []string {
	raw := strings.TrimSpace(os.Getenv("APIDUO_STUDIO_IDENTITY_REALMS"))
	if raw == "" {
		return []string{"default"}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{"default"}
	}
	return out
}

func (s *studioProviderState) listSites(ctx context.Context, db *gorm.DB) ([]studioSiteConfig, error) {
	raw := strings.TrimSpace(os.Getenv("APIDUO_STUDIO_SITES"))
	s.mu.Lock()
	if time.Since(s.sitesLoaded) < time.Minute {
		cached := append([]studioSiteConfig(nil), s.sites...)
		s.mu.Unlock()
		if len(cached) > 0 {
			return cached, nil
		}
	}
	s.mu.Unlock()

	var sites []studioSiteConfig
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &sites); err != nil {
			return nil, fmt.Errorf("invalid APIDUO_STUDIO_SITES JSON: %w", err)
		}
	} else {
		// sites 表最小依赖 site_id / site_kind，name 从 brand_json 解析不到就用 site_id 或配置覆盖。
		brandRows := make([]struct {
			SiteId    string         `gorm:"column:site_id"`
			Kind      string         `gorm:"column:site_kind"`
			BrandJson sql.NullString `gorm:"column:brand_json"`
		}, 0)
		if err := db.WithContext(ctx).Table("sites").Select("site_id, site_kind, brand_json").
			Where("status IN ?", []string{"online", "maintenance"}).Find(&brandRows).Error; err != nil {
			return nil, err
		}
		for i, r := range brandRows {
			if strings.TrimSpace(r.SiteId) == "" {
				continue
			}
			name := r.SiteId
			if r.BrandJson.Valid && r.BrandJson.String != "" {
				var b map[string]any
				if json.Unmarshal([]byte(r.BrandJson.String), &b) == nil {
					if n, ok := b["name"].(string); ok && strings.TrimSpace(n) != "" {
						name = n
					}
				}
			}
			sites = append(sites, s.configFor(studioSiteConfig{
				SiteID: r.SiteId, Name: name, Kind: r.Kind, Order: 100 + i*10,
			}))
		}
	}
	seenSite := make(map[string]bool, len(sites))
	validSites := sites[:0]
	for i := range sites {
		sites[i].SiteID = strings.TrimSpace(sites[i].SiteID)
		if sites[i].SiteID == "" || len(sites[i].SiteID) > 32 || seenSite[sites[i].SiteID] {
			continue
		}
		seenSite[sites[i].SiteID] = true
		sites[i] = s.configFor(sites[i])
		if sites[i].Order == 0 {
			sites[i].Order = 100 + i*10
		}
		validSites = append(validSites, sites[i])
	}
	sites = validSites
	s.mu.Lock()
	s.sites = append([]studioSiteConfig(nil), sites...)
	s.sitesLoaded = time.Now()
	s.mu.Unlock()
	return sites, nil
}

// userIDMapping 在 (site 无关的) Studio users 表中按 external_id 找到 studio_user_id。
type studioUserRef struct {
	ID            int64          `gorm:"column:id"`
	ExternalID    sql.NullString `gorm:"column:external_id"`
	IdentityRealm string         `gorm:"column:identity_realm"`
}

func (s *studioProviderState) lookupStudioUserIDs(ctx context.Context, db *gorm.DB, apiduoIDs []int) (map[int]int64, map[int]bool, error) {
	out := make(map[int]int64)
	conflicted := make(map[int]bool)
	if len(apiduoIDs) == 0 {
		return out, conflicted, nil
	}
	col := s.idCol()
	// 账号唯一性纪律：同一 external_id 在允许 realm 内匹配多行时绝不静默挑一个账号发钱。
	// 冲突用户单独放进 conflicted 集合，由调用方决定拒绝或降级展示，不影响同页其它正常用户。
	q := db.WithContext(ctx).Table("users").Where("identity_realm IN ?", s.realms())
	if col == "id" {
		q = q.Where("id IN ?", apiduoIDs)
	} else {
		strIDs := make([]string, 0, len(apiduoIDs))
		for _, id := range apiduoIDs {
			strIDs = append(strIDs, strconv.Itoa(id))
		}
		q = q.Where("external_id IN ? OR TRIM(external_id) IN ?", strIDs, strIDs).Where("external_id IS NOT NULL")
	}
	var refs []studioUserRef
	if err := q.Select("id, external_id, identity_realm").Order("id ASC").Find(&refs).Error; err != nil {
		common.SysLog(common.LogText("studio users lookup failed: %s", err.Error()))
		return nil, nil, err
	}
	if col == "id" {
		byID := make(map[int64]int, len(refs))
		for _, r := range refs {
			byID[r.ID]++
		}
		for _, aid := range apiduoIDs {
			if byID[int64(aid)] > 1 {
				conflicted[aid] = true
			} else if byID[int64(aid)] == 1 {
				out[aid] = int64(aid)
			}
		}
		return out, conflicted, nil
	}
	byExt := make(map[string][]int64, len(refs))
	for _, r := range refs {
		if r.ExternalID.Valid {
			key := strings.TrimSpace(r.ExternalID.String)
			byExt[key] = append(byExt[key], r.ID)
		}
	}
	for _, aid := range apiduoIDs {
		cands := byExt[strconv.Itoa(aid)]
		if len(cands) == 0 {
			continue
		}
		if len(cands) > 1 {
			common.SysLog(common.LogText("studio users external_id %d matches %d accounts in allowed realms, refusing ambiguous mapping", aid, len(cands)))
			conflicted[aid] = true
			continue
		}
		out[aid] = cands[0]
	}
	return out, conflicted, nil
}

// StudioUnitLabel 将原生量纲代码转为中文/英文通用后缀；返回格式化函数闭包供展示使用。
func StudioUnitLabel(unitCode string) string {
	switch unitCode {
	case "point":
		return "点"
	case "image_count":
		return "张"
	case "video_ms":
		return "秒"
	case "src_char":
		return "字符"
	case "output_kchar":
		return "千字"
	case "call_std", "call_deep":
		return "次"
	case "storage_mb":
		return "MB"
	default:
		if unitCode == "" {
			return "单位"
		}
		return unitCode
	}
}

// FormatStudioUnitAmount 仅在同一物理量纲内部做展示换算（ms→秒、MB→GB），绝不跨量纲折算。
func FormatStudioUnitAmount(unitCode string, amount int64) string {
	switch unitCode {
	case "video_ms":
		sec := float64(amount) / 1000.0
		if amount%1000 == 0 {
			return fmt.Sprintf("%.0f 秒", sec)
		}
		return fmt.Sprintf("%.1f 秒", sec)
	case "storage_mb":
		if amount >= 1024 {
			return fmt.Sprintf("%.1f GB", float64(amount)/1024.0)
		}
		return fmt.Sprintf("%d MB", amount)
	default:
		return fmt.Sprintf("%s %s", commaInt64(amount), StudioUnitLabel(unitCode))
	}
}

func commaInt64(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var parts []string
	for len(s) > 3 {
		parts = append([]string{s[len(s)-3:]}, parts...)
		s = s[:len(s)-3]
	}
	parts = append([]string{s}, parts...)
	res := strings.Join(parts, ",")
	if neg {
		return "-" + res
	}
	return res
}

// ---------------------------------------------------------------------------
// 单个站点的业务域 Provider（一个 site_id 一个实例）
// ---------------------------------------------------------------------------

type studioSiteDomainProvider struct {
	site studioSiteConfig
}

func (p *studioSiteDomainProvider) domainID() string {
	return "ledger:" + p.site.SiteID
}

func (p *studioSiteDomainProvider) Descriptor() UserDomainDescriptor {
	filters := []UserDomainFilterOption{
		{Value: UserDomainFilterHasActive, Label: "Has active entitlement"},
		{Value: UserDomainFilterExhausted, Label: "Plan quota exhausted"},
		{Value: UserDomainFilterNone, Label: "No available quota"},
		{Value: UserDomainFilterNever, Label: "No account on this site"},
	}
	var actions []UserDomainActionDescriptor
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APIDUO_STUDIO_ENABLE_COMPENSATION")), "true") {
		unitOptions := []string{"point", "image_count", "video_ms", "src_char", "output_kchar", "call_std", "call_deep", "storage_mb"}
		if p.site.UnitCode != "" {
			unitOptions = []string{p.site.UnitCode}
			for _, u := range []string{"point", "image_count", "video_ms"} {
				if u != p.site.UnitCode {
					unitOptions = append(unitOptions, u)
				}
			}
		}
		actions = append(actions, UserDomainActionDescriptor{
			ActionKey:    "grant_compensation",
			Label:        "Grant compensation quota",
			Description:  "Grants a new quota grant batch to this user on the selected site (does not modify existing batches) and writes an immutable ledger entry and audit log.",
			Style:        "default",
			RequireScope: "billing:write",
			Fields: []UserDomainActionField{
				{Name: "unit_code", Label: "Quota unit (unit_code)", Type: "select", Required: true, Options: unitOptions},
				{Name: "pool_tier", Label: "Pool tier (pool_tier)", Type: "text", Required: false, Placeholder: "*"},
				{Name: "amount", Label: "Amount (native smallest unit)", Type: "integer", Required: true, Placeholder: "e.g. 1000"},
				{Name: "expires_days", Label: "Validity days (0 = never expires)", Type: "integer", Required: false, Placeholder: "0"},
			},
		})
	}
	return UserDomainDescriptor{
		ID:            p.domainID(),
		Kind:          UserDomainKindLedger,
		Name:          p.site.Name,
		Icon:          p.site.Icon,
		Order:         p.site.Order,
		ColumnDefault: true,
		Enabled:       true,
		Filters:       filters,
		Actions:       actions,
	}
}

// studioPoolAgg 按 (studio_user_id, unit_code, pool_tier) 聚合未过期 active 批次。
type studioPoolAgg struct {
	UserID     int64
	UnitCode   string
	PoolTier   string
	Total      int64
	Used       int64
	Held       int64
	GrantCount int64
	NearestExp sql.NullTime
}

func (p *studioSiteDomainProvider) queryActivePools(ctx context.Context, db *gorm.DB, studioUserIDs []int64) ([]studioPoolAgg, error) {
	if len(studioUserIDs) == 0 {
		return nil, nil
	}
	rows := make([]struct {
		UserID     int64
		UnitCode   string `gorm:"column:unit_code"`
		PoolTier   string `gorm:"column:pool_tier"`
		Total      int64
		Used       int64
		Held       int64
		GrantCount int64          `gorm:"column:grant_count"`
		NearestExp sql.NullString `gorm:"column:nearest_exp"`
	}, 0)
	now := time.Now()
	err := db.WithContext(ctx).Table("quota_grants").
		Select(`user_id, unit_code, pool_tier,
			CAST(SUM(amount_total) AS SIGNED) AS total,
			CAST(SUM(amount_used) AS SIGNED) AS used,
			CAST(SUM(amount_held) AS SIGNED) AS held,
			COUNT(*) AS grant_count,
			MIN(CASE WHEN expires_at IS NOT NULL AND expires_at > ? THEN expires_at ELSE NULL END) AS nearest_exp`, now).
		Where("site_id = ? AND status = ? AND (expires_at IS NULL OR expires_at > ?)", p.site.SiteID, "active", now).
		Where("user_id IN ?", studioUserIDs).
		Group("user_id, unit_code, pool_tier").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]studioPoolAgg, 0, len(rows))
	for _, r := range rows {
		out = append(out, studioPoolAgg{
			UserID: r.UserID, UnitCode: r.UnitCode, PoolTier: r.PoolTier,
			Total: r.Total, Used: r.Used, Held: r.Held, GrantCount: r.GrantCount, NearestExp: parseDBTimeString(r.NearestExp.String),
		})
	}
	return out, nil
}

func (p *studioSiteDomainProvider) Summaries(ctx context.Context, userIDs []int) map[int]*UserDomainSummary {
	out := make(map[int]*UserDomainSummary, len(userIDs))
	for _, aid := range userIDs {
		out[aid] = &UserDomainSummary{
			Domain: p.domainID(), Kind: UserDomainKindLedger, Status: "idle",
			Headline: p.site.Name, SubText: "No account on this site", PrimaryText: "—",
		}
	}
	db, err := studioExt.getDB()
	if err != nil || !studioExt.allowQuery() {
		for _, s := range out {
			s.Status = "error"
			s.SubText = "External ledger unavailable (circuit breaker open)"
			s.PrimaryText = "Query failed"
		}
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	sidToAid := make(map[int64]int)
	studioIDs := make([]int64, 0)
	idMap, conflicted, lookupErr := studioExt.lookupStudioUserIDs(ctx, db, userIDs)
	if lookupErr != nil {
		studioExt.reportQueryResult(false)
		for _, s := range out {
			s.Status = "error"
			s.SubText = "External ledger query timed out or failed"
			s.PrimaryText = "Query failed"
		}
		return out
	}
	for aid := range conflicted {
		out[aid] = &UserDomainSummary{
			Domain: p.domainID(), Kind: UserDomainKindLedger, Status: "error",
			Headline: p.site.Name, SubText: "Multiple site accounts matched; check binding configuration", PrimaryText: "Mapping conflict",
		}
	}
	for aid, sid := range idMap {
		sidToAid[sid] = aid
		studioIDs = append(studioIDs, sid)
	}
	if len(studioIDs) == 0 {
		return out
	}

	pools, err := p.queryActivePools(ctx, db, studioIDs)
	if err != nil {
		common.SysLog(common.LogText("studio pools summary failed (%s): %s", p.site.SiteID, err.Error()))
		studioExt.reportQueryResult(false)
		for _, s := range out {
			s.Status = "error"
			s.SubText = "External ledger quota query failed"
			s.PrimaryText = "Query failed"
		}
		return out
	}
	studioExt.reportQueryResult(true)

	type subRow struct {
		UserID int64
		Cnt    int64
	}
	var subs []subRow
	now := time.Now()
	_ = db.WithContext(ctx).Table("subscriptions").
		Select("user_id, COUNT(*) AS cnt").
		Where("site_id = ? AND status = ? AND expire_at > ?", p.site.SiteID, "active", now).
		Where("user_id IN ?", studioIDs).Group("user_id").Scan(&subs).Error
	subMap := make(map[int64]int64, len(subs))
	for _, s := range subs {
		subMap[s.UserID] = s.Cnt
	}

	var jobCounts []subRow
	since := now.Add(-7 * 24 * time.Hour)
	_ = db.WithContext(ctx).Table("jobs").
		Select("user_id, COUNT(*) AS cnt").
		Where("site_id = ? AND created_at >= ?", p.site.SiteID, since).
		Where("user_id IN ?", studioIDs).Group("user_id").Scan(&jobCounts).Error
	jobMap := make(map[int64]int64, len(jobCounts))
	for _, j := range jobCounts {
		jobMap[j.UserID] = j.Cnt
	}

	// 统计曾拥有但已全部过期的用户（用于 expired_only 筛选）
	type histRow struct{ UserID int64 }
	var histRows []histRow
	_ = db.WithContext(ctx).Table("quota_grants").
		Select("DISTINCT user_id").Where("site_id = ?", p.site.SiteID).
		Where("user_id IN ?", studioIDs).Scan(&histRows).Error
	hasHistory := make(map[int64]bool, len(histRows))
	for _, h := range histRows {
		hasHistory[h.UserID] = true
	}

	poolsByUser := make(map[int64][]studioPoolAgg)
	for _, pool := range pools {
		poolsByUser[pool.UserID] = append(poolsByUser[pool.UserID], pool)
	}

	for sid, aid := range sidToAid {
		sum := out[aid]
		sum.Active = subMap[sid] > 0 || len(poolsByUser[sid]) > 0
		userPools := poolsByUser[sid]
		sort.Slice(userPools, func(i, j int) bool {
			if userPools[i].UnitCode != userPools[j].UnitCode {
				return userPools[i].UnitCode < userPools[j].UnitCode
			}
			return userPools[i].PoolTier < userPools[j].PoolTier
		})
		// 按主量纲挑选首选池（若站点配置了 UnitCode 优先，其次池非空池）
		var primary *studioPoolAgg
		for i := range userPools {
			if p.site.UnitCode != "" && userPools[i].UnitCode == p.site.UnitCode {
				primary = &userPools[i]
				break
			}
		}
		if primary == nil && len(userPools) > 0 {
			primary = &userPools[0]
		}

		var metrics []UserDomainMetric
		if subMap[sid] > 0 {
			metrics = append(metrics, UserDomainMetric{Label: "Active subscription count", Value: subMap[sid]})
		}
		if jobMap[sid] > 0 {
			metrics = append(metrics, UserDomainMetric{Label: "Tasks in last 7 days", Value: jobMap[sid]})
		}

		switch {
		case primary != nil:
			remaining := primary.Total - primary.Used - primary.Held
			pct := 0
			if primary.Total > 0 {
				pct = int(min64(100, (primary.Used+primary.Held)*100/max64(1, primary.Total)))
			}
			sum.Percent = &pct
			sum.PrimaryText = FormatStudioUnitAmount(primary.UnitCode, remaining)
			sum.SubText = "Available / Total " + FormatStudioUnitAmount(primary.UnitCode, primary.Total)
			poolLabel := primary.PoolTier
			if poolLabel == "" {
				poolLabel = "*"
			}
			if len(userPools) > 1 {
				sum.Headline = fmt.Sprintf("%s · %s", poolLabel, StudioUnitLabel(primary.UnitCode))
				others := make([]string, 0, 2)
				for i := range userPools {
					o := &userPools[i]
					if o.UnitCode == primary.UnitCode && o.PoolTier == primary.PoolTier {
						continue
					}
					remO := o.Total - o.Used - o.Held
					if remO < 0 {
						remO = 0
					}
					labelO := o.PoolTier
					if labelO == "" {
						labelO = "*"
					}
					others = append(others, fmt.Sprintf("%s: %s", labelO, FormatStudioUnitAmount(o.UnitCode, remO)))
				}
				if len(others) > 0 {
					sum.SubText = strings.Join(others, " · ")
				} else {
					sum.SubText = "Total " + FormatStudioUnitAmount(primary.UnitCode, primary.Total)
				}
			} else {
				sum.Headline = poolLabel + " · " + StudioUnitLabel(primary.UnitCode)
				sum.SubText = "Available / Total " + FormatStudioUnitAmount(primary.UnitCode, primary.Total)
			}
			if primary.Total > 0 && remaining <= 0 {
				// 主展示池耗尽即标记 exhausted，筛选 Exhausted 采用同一主池口径（见 filterExhaustedStudioUserIDs）。
				sum.Status = "exhausted"
				sum.Badge = "Plan quota exhausted"
			} else if pct >= 85 {
				sum.Status = "warning"
			} else {
				sum.Status = "ok"
			}
		case subMap[sid] > 0:
			sum.Status = "ok"
			sum.Headline = fmt.Sprintf("%d active subscription(s)", subMap[sid])
			sum.PrimaryText = "Active"
			sum.SubText = "Subscription entitlement active"
		case hasHistory[sid]:
			sum.Status = "expired"
			sum.Headline = p.site.Name
			sum.PrimaryText = "Expired"
			sum.Badge = "Expired"
		default:
			sum.Headline = p.site.Name
			sum.PrimaryText = "0"
			sum.SubText = "No active quota grants yet"
		}
		sum.Metrics = metrics
		sum.Raw = map[string]any{
			"site_id":        p.site.SiteID,
			"studio_user_id": sid,
			"sub_count":      subMap[sid],
			"job_7d":         jobMap[sid],
			"pool_count":     len(userPools),
		}
	}
	return out
}

func (p *studioSiteDomainProvider) FilterUserIDs(ctx context.Context, filterValue string) ([]int, error) {
	db, err := studioExt.getDB()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// never：从未在该站点持有任何配额批次的 apiduo 用户（按绑定关系反查）。
	if filterValue == UserDomainFilterNever || filterValue == "never" {
		exts := make([]string, 0)
		if err := db.WithContext(ctx).Table("users").Where("identity_realm IN ?", studioExt.realms()).Pluck("external_id", &exts).Error; err != nil {
			return nil, err
		}
		bound := make(map[int]bool, len(exts))
		for _, s := range exts {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
				bound[n] = true
			}
		}
		// 口径与列表展示（Summaries: quota_grants ∪ 生效 subscriptions）一致：从未持有批次且无生效订阅才算「未开通」。
		siteStudioIDs := make([]int64, 0)
		if err := db.WithContext(ctx).Raw(`SELECT DISTINCT user_id FROM quota_grants WHERE site_id = ?
			UNION SELECT DISTINCT user_id FROM subscriptions WHERE site_id = ? AND status = ? AND expire_at > ?`,
			p.site.SiteID, p.site.SiteID, "active", time.Now()).Scan(&siteStudioIDs).Error; err != nil {
			return nil, err
		}
		usedExt := make(map[int]bool)
		for start := 0; start < len(siteStudioIDs); start += 1000 {
			end := min(start+1000, len(siteStudioIDs))
			if studioExt.idCol() == "id" {
				for _, sid := range siteStudioIDs[start:end] {
					if sid > 0 {
						usedExt[int(sid)] = true
					}
				}
				continue
			}
			subExts := make([]string, 0)
			if err := db.WithContext(ctx).Table("users").Where("id IN ? AND external_id IS NOT NULL", siteStudioIDs[start:end]).Pluck("external_id", &subExts).Error; err != nil {
				return nil, err
			}
			for _, s := range subExts {
				if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
					usedExt[n] = true
				}
			}
		}
		var localIDs []int
		if err := DB.WithContext(ctx).Model(&User{}).Unscoped().Where("deleted_at IS NULL").Pluck("id", &localIDs).Error; err != nil {
			return nil, err
		}
		out := make([]int, 0)
		for _, id := range localIDs {
			if !usedExt[id] {
				out = append(out, id)
			}
		}
		if len(out) == 0 {
			return []int{-1}, nil
		}
		return out, nil
	}

	studioIDs, err := p.studioUserIDsForFilter(ctx, db, filterValue)
	if err != nil {
		return nil, err
	}
	if filterValue == UserDomainFilterNone {
		// UserDomainFilterNone 在 studioUserIDsForFilter 里表达的是「需排除的活跃用户集合」
		return p.excludeStudioUsersFromLocal(ctx, db, studioIDs)
	}
	if studioIDs == nil || len(studioIDs) == 0 {
		return []int{-1}, nil
	}
	return p.mapStudioIDsToApiduo(ctx, db, studioIDs)
}

func (p *studioSiteDomainProvider) excludeStudioUsersFromLocal(ctx context.Context, db *gorm.DB, excludedStudioIDs []int64) ([]int, error) {
	var excludedLocalIDs []int
	if studioExt.idCol() == "id" {
		for _, sid := range excludedStudioIDs {
			if sid > 0 {
				excludedLocalIDs = append(excludedLocalIDs, int(sid))
			}
		}
	} else if len(excludedStudioIDs) > 0 {
		exts := make([]string, 0, len(excludedStudioIDs))
		for start := 0; start < len(excludedStudioIDs); start += 1000 {
			end := min(start+1000, len(excludedStudioIDs))
			var part []string
			if err := db.WithContext(ctx).Table("users").Where("id IN ?", excludedStudioIDs[start:end]).Pluck("external_id", &part).Error; err != nil {
				return nil, err
			}
			exts = append(exts, part...)
		}
		for _, s := range exts {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
				excludedLocalIDs = append(excludedLocalIDs, n)
			}
		}
	}
	q := DB.WithContext(ctx).Model(&User{}).Unscoped().Where("deleted_at IS NULL").Select("id")
	if len(excludedLocalIDs) > 0 {
		q = q.Where("id NOT IN ?", excludedLocalIDs)
	}
	ids := make([]int, 0)
	if err := q.Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []int{-1}, nil
	}
	return ids, nil
}

func (p *studioSiteDomainProvider) mapStudioIDsToApiduo(ctx context.Context, db *gorm.DB, studioIDs []int64) ([]int, error) {
	if studioExt.idCol() == "id" {
		ids := make([]int, 0, len(studioIDs))
		for _, sid := range studioIDs {
			ids = append(ids, int(sid))
		}
		return ids, nil
	}
	extIDs := make([]string, 0, len(studioIDs))
	for start := 0; start < len(studioIDs); start += 1000 {
		end := min(start+1000, len(studioIDs))
		var part []string
		if err := db.WithContext(ctx).Table("users").Where("id IN ?", studioIDs[start:end]).Pluck("external_id", &part).Error; err != nil {
			return nil, err
		}
		extIDs = append(extIDs, part...)
	}
	ids := make([]int, 0, len(extIDs))
	for _, s := range extIDs {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return []int{-1}, nil
	}
	return ids, nil
}

func (p *studioSiteDomainProvider) allActivePoolAgg(ctx context.Context, db *gorm.DB) ([]studioPoolAgg, error) {
	now := time.Now()
	rows := make([]struct {
		UserID   int64
		Total    int64
		Used     int64
		Held     int64
		UnitCode string `gorm:"column:unit_code"`
		PoolTier string `gorm:"column:pool_tier"`
	}, 0)
	err := db.WithContext(ctx).Table("quota_grants").
		Select("user_id, unit_code, pool_tier, CAST(SUM(amount_total) AS SIGNED) AS total, CAST(SUM(amount_used) AS SIGNED) AS used, CAST(SUM(amount_held) AS SIGNED) AS held").
		Where("site_id = ? AND status = ? AND (expires_at IS NULL OR expires_at > ?)", p.site.SiteID, "active", now).
		Group("user_id, unit_code, pool_tier").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]studioPoolAgg, 0, len(rows))
	for _, r := range rows {
		out = append(out, studioPoolAgg{UserID: r.UserID, UnitCode: r.UnitCode, PoolTier: r.PoolTier, Total: r.Total, Used: r.Used, Held: r.Held})
	}
	return out, nil
}

func (p *studioSiteDomainProvider) studioUserIDsForFilter(ctx context.Context, db *gorm.DB, filterValue string) ([]int64, error) {
	switch filterValue {
	case UserDomainFilterHasActive:
		// 与 Summaries 的 Active = (生效订阅数 > 0 || 存在活跃配额池) 保持一致
		ids := make([]int64, 0)
		if err := db.WithContext(ctx).Raw(`SELECT DISTINCT user_id FROM subscriptions WHERE site_id = ? AND status = ? AND expire_at > ?
			UNION SELECT DISTINCT user_id FROM quota_grants WHERE site_id = ? AND status = ? AND (expires_at IS NULL OR expires_at > ?)`,
			p.site.SiteID, "active", time.Now(), p.site.SiteID, "active", time.Now()).Scan(&ids).Error; err != nil {
			return nil, err
		}
		return ids, nil
	case UserDomainFilterExhausted:
		// 与 Summaries 的 status=="exhausted" 严格一致：先按相同优先级选主展示池，再判断该主池剩余 <= 0。
		// 注意不同 unit_code 的池绝不合并相加（单位守恒红线），只做同 unit_code+pool_tier 聚合后的主池比对。
		agg, err := p.allActivePoolAgg(ctx, db)
		if err != nil {
			return nil, err
		}
		byUser := make(map[int64][]studioPoolAgg)
		uids := make([]int64, 0)
		for _, a := range agg {
			if _, seen := byUser[a.UserID]; !seen {
				uids = append(uids, a.UserID)
			}
			byUser[a.UserID] = append(byUser[a.UserID], a)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		ids := make([]int64, 0)
		for _, uid := range uids {
			pools := byUser[uid]
			sort.Slice(pools, func(i, j int) bool {
				if pools[i].UnitCode != pools[j].UnitCode {
					return pools[i].UnitCode < pools[j].UnitCode
				}
				return pools[i].PoolTier < pools[j].PoolTier
			})
			var primary *studioPoolAgg
			for i := range pools {
				if p.site.UnitCode != "" && pools[i].UnitCode == p.site.UnitCode {
					primary = &pools[i]
					break
				}
			}
			if primary == nil && len(pools) > 0 {
				primary = &pools[0]
			}
			if primary != nil && primary.Total > 0 && primary.Total-primary.Used-primary.Held <= 0 {
				ids = append(ids, uid)
			}
		}
		return ids, nil
	case UserDomainFilterNone:
		// 与 Summaries 的「无生效订阅且无可用配额」语义一致：所有非耗尽用户排除（含持有订阅但无批次者）
		activeIDs, err := p.studioUserIDsForFilter(ctx, db, UserDomainFilterHasActive)
		if err != nil {
			return nil, err
		}
		if len(activeIDs) == 0 {
			// 没有任何活跃用户时，返回 null 表示调用方不做 id IN 限制（不能返回空切片，否则会被当作「零命中」）
			return nil, nil
		}
		return activeIDs, nil
	}
	return nil, nil
}

func (p *studioSiteDomainProvider) Detail(ctx context.Context, userID int) (*UserDomainDetailPayload, error) {
	db, err := studioExt.getDB()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sumMap := p.Summaries(ctx, []int{userID})
	sum := sumMap[userID]
	sidMap, conflicted, lookupErr := studioExt.lookupStudioUserIDs(ctx, db, []int{userID})
	if lookupErr != nil {
		return nil, fmt.Errorf("查询外部账本用户绑定失败: %w", lookupErr)
	}
	sid, found := sidMap[userID]
	if conflicted[userID] {
		payloadErr := &UserDomainDetailPayload{
			DomainID: p.domainID(), Summary: sum, Available: false,
			Notes: []string{"该用户在当前站点匹配到多个账户（external_id 不唯一），请先在 Studio 侧清理绑定后再查看或发放补偿。"},
		}
		return payloadErr, nil
	}
	payload := &UserDomainDetailPayload{
		DomainID: p.domainID(), Summary: sum, Available: true,
	}
	if !found {
		payload.Notes = []string{fmt.Sprintf("该用户尚未绑定「%s」站点账户（按 %s 精确匹配，未按用户名模糊关联）。", p.site.Name, studioExt.idCol())}
		return payload, nil
	}

	// 1) 配额池汇总（按 unit_code + pool_tier 聚合，不跨单位相加）
	pools, err := p.queryActivePools(ctx, db, []int64{sid})
	if err != nil {
		return nil, fmt.Errorf("查询配额池失败: %w", err)
	}
	poolItems := make([]UserDomainPoolSection, 0, len(pools))
	var stats []UserDomainMetric
	for _, pool := range pools {
		rem := pool.Total - pool.Used - pool.Held
		if rem < 0 {
			rem = 0
		}
		usedPct := 0
		if pool.Total > 0 {
			usedPct = int(min64(100, (pool.Used+pool.Held)*100/max64(1, pool.Total)))
		}
		status := "active"
		if pool.Total > 0 && rem <= 0 {
			status = "exhausted"
		}
		var exp int64
		if pool.NearestExp.Valid {
			exp = pool.NearestExp.Time.Unix()
		}
		poolItems = append(poolItems, UserDomainPoolSection{
			SiteID: p.site.SiteID, PoolTier: pool.PoolTier, UnitCode: pool.UnitCode,
			Title: pool.PoolTier + " · " + StudioUnitLabel(pool.UnitCode),
			Used:  pool.Used, Held: pool.Held, Total: pool.Total, Percent: usedPct,
			ExpiresAt: exp, PoolKind: "quota_pool", Status: status,
		})
		stats = append(stats, UserDomainMetric{
			Label: "Available · Pool " + pool.PoolTier, Unit: pool.UnitCode,
			Value: rem, DisplayText: FormatStudioUnitAmount(pool.UnitCode, rem),
		})
	}

	// 2) 最近配额批次（FEFO 视角）
	type grantRow struct {
		ID         int64
		GrantType  string     `gorm:"column:grant_type"`
		UnitCode   string     `gorm:"column:unit_code"`
		PoolTier   string     `gorm:"column:pool_tier"`
		Total      int64      `gorm:"column:amount_total"`
		Used       int64      `gorm:"column:amount_used"`
		Held       int64      `gorm:"column:amount_held"`
		ExpiresAt  *time.Time `gorm:"column:expires_at"`
		SourceType string     `gorm:"column:source_type"`
		Status     string
	}
	var grants []grantRow
	if err := db.WithContext(ctx).Table("quota_grants").
		Where("site_id = ? AND user_id = ?", p.site.SiteID, sid).
		Order("(expires_at IS NULL) ASC, expires_at ASC, id ASC").Limit(30).Scan(&grants).Error; err != nil {
		return nil, fmt.Errorf("查询配额批次失败: %w", err)
	}
	grantItems := make([]UserDomainItemRow, 0, len(grants))
	for _, g := range grants {
		st := g.Status
		if g.ExpiresAt != nil && g.ExpiresAt.Before(time.Now()) {
			st = "expired"
		}
		expText := "永不过期"
		if g.ExpiresAt != nil {
			expText = g.ExpiresAt.Format("2006-01-02 15:04")
		}
		pct := 0
		if g.Total > 0 {
			pct = int(min64(100, (g.Used+g.Held)*100/max64(1, g.Total)))
		}
		grantItems = append(grantItems, UserDomainItemRow{
			Title:    fmt.Sprintf("批次 #%d · %s", g.ID, FormatStudioUnitAmount(g.UnitCode, g.Total-g.Used)),
			Subtitle: fmt.Sprintf("已用 %s · 冻结 %s", FormatStudioUnitAmount(g.UnitCode, g.Used), FormatStudioUnitAmount(g.UnitCode, g.Held)),
			Status:   st,
			Percent:  &pct,
			Fields: map[string]string{
				"类型":   g.GrantType,
				"池层级":  g.PoolTier,
				"来源":   g.SourceType,
				"到期时间": expText,
			},
		})
	}

	// 3) 订阅实例
	type subItem struct {
		ID        int64
		SKUCode   string `gorm:"column:sku_code"`
		Status    string
		PeriodEnd *time.Time `gorm:"column:period_end"`
		ExpireAt  *time.Time `gorm:"column:expire_at"`
	}
	var subs []subItem
	if err := db.WithContext(ctx).Table("subscriptions").
		Where("site_id = ? AND user_id = ?", p.site.SiteID, sid).
		Order("id DESC").Limit(10).Scan(&subs).Error; err != nil {
		return nil, fmt.Errorf("查询订阅实例失败: %w", err)
	}
	subItems := make([]UserDomainItemRow, 0, len(subs))
	for _, s := range subs {
		endText := "—"
		if s.ExpireAt != nil {
			endText = s.ExpireAt.Format("2006-01-02 15:04")
		}
		subItems = append(subItems, UserDomainItemRow{
			Title:  "订阅 · " + s.SKUCode,
			Status: s.Status,
			Fields: map[string]string{"到期时间": endText},
		})
	}

	// 4) 最近订单（本站独立核算）
	type orderItem struct {
		TradeNo   string  `gorm:"column:trade_no"`
		SKUCode   string  `gorm:"column:sku_code"`
		AmountCNY float64 `gorm:"column:amount_cny"`
		Status    string
		CreatedAt *time.Time `gorm:"column:created_at"`
	}
	var orders []orderItem
	if err := db.WithContext(ctx).Table("orders").
		Select("trade_no, sku_code, amount_cny, status, created_at").
		Where("site_id = ? AND user_id = ?", p.site.SiteID, sid).
		Order("created_at DESC").Limit(10).Scan(&orders).Error; err != nil {
		return nil, fmt.Errorf("查询站点订单失败: %w", err)
	}
	orderItems := make([]UserDomainItemRow, 0, len(orders))
	var paidSum float64
	for _, o := range orders {
		if o.Status == "paid" || o.Status == "success" || o.Status == "completed" {
			paidSum += o.AmountCNY
		}
		ct := "—"
		if o.CreatedAt != nil {
			ct = o.CreatedAt.Format("2006-01-02 15:04")
		}
		orderItems = append(orderItems, UserDomainItemRow{
			Title:    fmt.Sprintf("¥%.2f · %s", o.AmountCNY, o.SKUCode),
			Subtitle: o.TradeNo,
			Status:   o.Status,
			Fields:   map[string]string{"下单时间": ct},
		})
	}
	if paidSum > 0 {
		stats = append(stats, UserDomainMetric{
			Label: "Recent paid amount (last 10 orders)", DisplayText: fmt.Sprintf("¥%.2f", paidSum),
		})
	}

	if len(poolItems) > 0 {
		payload.Sections = append(payload.Sections, UserDomainDetailSection{
			Kind: "pools", Title: "配额池汇总（按单位 + 池层级守恒）",
			Note:  "遵循单位守恒：不同量纲（点 / 张 / 秒）绝不互相折算；同池内按 FEFO（先到期先扣）扣减。",
			Pools: poolItems,
		})
	}
	if len(grantItems) > 0 {
		payload.Sections = append(payload.Sections, UserDomainDetailSection{
			Kind: "items", Title: "配额批次明细（quota_grants）",
			Items: grantItems,
		})
	}
	if len(subItems) > 0 {
		payload.Sections = append(payload.Sections, UserDomainDetailSection{
			Kind: "items", Title: "订阅实例（subscriptions）", Items: subItems,
		})
	}
	if len(orderItems) > 0 {
		payload.Sections = append(payload.Sections, UserDomainDetailSection{
			Kind: "items", Title: "本站最近订单（orders）", Items: orderItems,
		})
	}
	payload.Stats = stats
	if len(payload.Sections) == 0 {
		payload.Notes = append(payload.Notes, "该账户在当前站点暂无配额批次、订阅或订单记录。")
	}
	return payload, nil
}

func (p *studioSiteDomainProvider) ExecuteAction(ctx context.Context, actx *UserDomainActionContext) (string, error) {
	if actx.ActionKey != "grant_compensation" {
		return "", ErrDomainActionNotSupported
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("APIDUO_STUDIO_ENABLE_COMPENSATION")), "true") {
		return "", domainParamError("Studio compensation is disabled on the server")
	}
	db, err := studioExt.getDB()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	// 先做幂等预查：已提交过的 request_id 直接返回原结果，不做参数二次变更校验、不写新批次。
	// 幂等键全局唯一且含完整 request_id（采用 SHA-256 定长派生，绝不截断前缀造成跨用户/跨请求碰撞）。
	// 同时依赖 ledger_entries.uk_idem 唯一索引兜底，任何冲突都会回滚整个事务（含 quota_grants 插入）。
	reqToken := strings.TrimSpace(fmt.Sprint(actx.Params["request_id"]))
	if reqToken == "" || reqToken == "<nil>" {
		return "", domainParamError("Missing idempotency request_id (please refresh the form and retry)")
	}
	if len(reqToken) > 128 {
		return "", domainParamError("request_id must not exceed 128 characters")
	}
	for _, r := range reqToken {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return "", domainParamError("request_id may only contain letters, digits, hyphens and underscores")
		}
	}
	idemHex := fmt.Sprintf("%x", common.Sha256Raw([]byte(p.site.SiteID+":"+reqToken)))
	idemKey := "admin-comp-idem:" + idemHex
	sourceID := "admin-comp:" + idemHex[:40] // 52 字符，严格小于 source_id VARCHAR(64) 上限

	// 校验顺序：先做完整参数校验，再查已有幂等记录（若已有记录但关键参数不同，明确拒绝以免掩盖前端状态串用）。
	reason := strings.TrimSpace(actx.Reason)
	if len([]rune(reason)) < 4 || len([]rune(reason)) > 500 {
		return "", domainParamError("Reason must be between 4 and 500 characters")
	}
	unitCode := strings.TrimSpace(fmt.Sprint(actx.Params["unit_code"]))
	if unitCode == "" || len(unitCode) > 32 {
		return "", domainParamError("Invalid unit_code")
	}
	switch unitCode {
	case "point", "image_count", "video_ms", "src_char", "output_kchar", "call_std", "call_deep", "storage_mb":
	default:
		return "", domainParamError("Unsupported unit_code: {{unit}}", map[string]any{"unit": unitCode})
	}
	amountF, ok := toFloat64Safe(actx.Params["amount"])
	if !ok || math.Trunc(amountF) != amountF || amountF < 1 || amountF > 100_000_000 {
		return "", domainParamError("Compensation amount must be an integer between 1 and 100,000,000")
	}
	amount := int64(amountF)
	poolTier := strings.TrimSpace(fmt.Sprint(actx.Params["pool_tier"]))
	if poolTier == "" || poolTier == "<nil>" {
		poolTier = "*"
	}
	// quota_grants.pool_tier 为 VARCHAR(24) NOT NULL：必须提前按字符数拒绝超长值，避免 MySQL 严格模式报错或静默截断后串池。
	if utf8.RuneCountInString(poolTier) > 24 {
		return "", domainParamError("pool_tier must not exceed 24 characters")
	}
	expiresDays := 0
	if v, exists := actx.Params["expires_days"]; exists && v != nil && fmt.Sprint(v) != "" {
		f, ok := toFloat64Safe(v)
		if !ok || math.Trunc(f) != f || f < 0 || f > 3650 {
			return "", domainParamError("expires_days must be an integer between 0 and 3650")
		}
		expiresDays = int(f)
	}

	var existingEntry struct {
		GrantID     int64  `gorm:"column:grant_id"`
		UserID      int64  `gorm:"column:user_id"`
		DeltaAmount int64  `gorm:"column:delta_amount"`
		UnitCode    string `gorm:"column:unit_code"`
	}
	existingLookup := db.WithContext(ctx).Table("ledger_entries").
		Select("grant_id, user_id, delta_amount, unit_code").
		Where("idempotency_key = ?", idemKey).Limit(1).Scan(&existingEntry)
	if existingLookup.Error != nil {
		return "", existingLookup.Error
	}
	if existingLookup.RowsAffected > 0 && existingEntry.GrantID > 0 {
		return fmt.Sprintf("该笔补偿此前已成功发放（重复提交已拦截，批次 #%d）", existingEntry.GrantID), nil
	}

	// 防止客服手滑把视频毫秒或张数发到未来点站：校验目标站点当前允许的 unit_code（若有历史批次则必须在其中）。
	// 用子查询去重而非 DISTINCT + LIMIT：避免站点历史量纲超过 50 种时恰好漏掉原生量纲。
	var existingUnits []string
	if e2 := db.WithContext(ctx).Table("quota_grants").Where("site_id = ?", p.site.SiteID).Distinct("unit_code").Limit(50).Pluck("unit_code", &existingUnits).Error; e2 != nil {
		return "", e2
	}
	if len(existingUnits) > 0 {
		foundUnit := false
		for _, u := range existingUnits {
			if u == unitCode {
				foundUnit = true
				break
			}
		}
		if !foundUnit {
			return "", domainParamError("This site only uses native unit(s) {{units}}; cross-unit compensation is not allowed", map[string]any{"units": strings.Join(existingUnits, ", ")})
		}
	}

	sidMap, conflicted, lookupErr := studioExt.lookupStudioUserIDs(ctx, db, []int{actx.UserID})
	if lookupErr != nil {
		return "", lookupErr
	}
	if conflicted[actx.UserID] {
		return "", domainParamError("This user maps to multiple accounts on the target site (mapping conflict); compensation was refused")
	}
	sid, found := sidMap[actx.UserID]
	if !found {
		return "", domainParamError("This user is not bound to an account on the target site; cannot grant compensation")
	}

	grantType := "quota"
	if unitCode == "point" {
		grantType = "bonus_point"
	}
	now := time.Now()
	var grantID int64

	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var expiresSQL any
		if expiresDays > 0 {
			expiresSQL = now.Add(time.Duration(expiresDays) * 24 * time.Hour)
		}
		res := tx.Exec(`INSERT INTO quota_grants
			(site_id, user_id, grant_type, unit_code, pool_tier, amount_total, amount_used, amount_held, start_at, expires_at, source_type, source_id, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, 0, ?, ?, 'admin', ?, 'active', ?)`,
			p.site.SiteID, sid, grantType, unitCode, poolTier, amount, now, expiresSQL, sourceID, now)
		if res.Error != nil {
			return res.Error
		}
		// GORM Exec 不填充 Statement.Result，用同一事务连接内的数据库自增 ID 函数精确取回刚插入的主键（绝不按非唯一 source_id 回查）。
		idFunc := "LAST_INSERT_ID()"
		if tx.Dialector.Name() == "sqlite" {
			idFunc = "last_insert_rowid()"
		}
		var gid int64
		if err := tx.Raw(`SELECT ` + idFunc).Row().Scan(&gid); err != nil || gid <= 0 {
			if err == nil {
				err = errors.New("failed to read inserted quota grant id")
			}
			return err
		}
		grantID = gid
		detailJSON, _ := json.Marshal(map[string]any{
			"reason":        reason,
			"operator_id":   actx.ActorID,
			"operator_role": actx.ActorRole,
			"pool_tier":     poolTier,
		})
		// 不可变账本流水（ledger_entries.idempotency_key 有唯一索引防重）
		return tx.Exec(`INSERT INTO ledger_entries
			(site_id, user_id, change_type, grant_id, unit_code, delta_amount, ref_type, ref_id, idempotency_key, detail_json, created_at)
			VALUES (?, ?, 'gift', ?, ?, ?, 'admin', ?, ?, ?, ?)`,
			p.site.SiteID, sid, grantID, unitCode, amount, sourceID, idemKey, string(detailJSON), now).Error
	})
	if err != nil {
		// 并发下另一请求已先插入相同 idempotency_key：确认唯一索引冲突后回查并按成功幂等返回，绝不重复发钱。
		// 回查超时用独立 3s 上下文（原请求 ctx 可能已超时），确保能向操作员确认该笔真实结果。
		if isDuplicateKeyError(err) {
			lookupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var existingGrantID int64
			if e := db.WithContext(lookupCtx).Table("ledger_entries").Where("idempotency_key = ?", idemKey).Limit(1).Pluck("grant_id", &existingGrantID).Error; e == nil && existingGrantID > 0 {
				// 并发重复分支不发成功审计（首次提交方已写审计），若回查无首次记录（例如极端情况下首事务也失败但 ledger 行已存在）则补写。
				return fmt.Sprintf("该笔补偿此前已成功发放（并发重复已拦截，批次 #%d）", existingGrantID), nil
			}
		}
		common.SysLog(common.LogText("studio compensation failed (site=%s user=%d idem=%s): %s", p.site.SiteID, actx.UserID, idemKey, err.Error()))
		return "", err
	}

	// 同时写入 apiduo 自身的操作审计日志（不写敏感信息）
	// 注意审计可见性：
	// - params 写入 Other.op，/api/audit/self 对普通用户开放（只剥离 admin_info/audit_info/root_info），因此绝不放客服内部备注明文 reason。
	// - adminInfo 传入后该条日志归为操作审计（AuditCategoryOperation），普通用户视图会剥离 admin_info。
	// - 归属记录到「目标用户 + 操作者」双侧：目标用户能查到「自己被发了多少、批次号是什么」，但看不到内部备注明文；操作员本人也能在自己的审计里查到。
	var ginCtx *gin.Context
	if c, ok := actx.GinContext.(*gin.Context); ok {
		ginCtx = c
	}
	params := map[string]any{
		"target_user_id": actx.UserID,
		"site_id":        p.site.SiteID,
		"unit_code":      unitCode,
		"pool_tier":      poolTier,
		"amount":         amount,
		"grant_id":       grantID,
		"source_id":      sourceID,
		"request_id":     reqToken,
		"reason_length":  utf8.RuneCountInString(reason),
		"reason_sha256":  fmt.Sprintf("%x", common.Sha256Raw([]byte(reason))),
	}
	adminInfo := &AuditAdminInfo{AdminID: actx.ActorID, AdminRole: actx.ActorRole, AuthMethod: "session"}
	var auditInfo *AuditRequestInfo
	if ginCtx != nil {
		adminInfo.AdminUsername = ginCtx.GetString("username")
		if ginCtx.GetBool("use_access_token") {
			adminInfo.AuthMethod = "access_token"
		}
		auditInfo = &AuditRequestInfo{
			Method: ginCtx.Request.Method, Route: ginCtx.FullPath(), Path: ginCtx.FullPath(),
			Status: ginCtx.Writer.Status(), Success: true,
		}
	}
	RecordOperationAuditLog(actx.ActorID, actx.ActorRole,
		"Studio domain quota compensation granted",
		actx.IP, "user.domain_compensation", params, adminInfo, auditInfo)

	// 目标用户侧也留一条可读的账本变更记录（归属 actx.UserID，方便用户在 /api/audit/self 对账；params 仅含公开数值与 sha256，无明文 reason）
	if actx.UserID != actx.ActorID {
		userParams := map[string]any{
			"target_user_id": actx.UserID,
			"site_id":        p.site.SiteID,
			"unit_code":      unitCode,
			"pool_tier":      poolTier,
			"amount":         amount,
			"grant_id":       grantID,
			"source_id":      sourceID,
			"operator_id":    actx.ActorID,
		}
		RecordOperationAuditLog(actx.UserID, common.RoleCommonUser,
			"Studio domain quota compensation credited",
			actx.IP, "user.domain_compensation_credit", userParams,
			&AuditAdminInfo{AdminID: actx.ActorID, AdminRole: actx.ActorRole, AuthMethod: adminInfo.AuthMethod}, auditInfo)
	}

	return fmt.Sprintf("已发放 %s（批次 #%d，流水号 %s）", FormatStudioUnitAmount(unitCode, amount), grantID, sourceID), nil
}

func (s *studioProviderState) allowQuery() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.consecutiveFail < 3 {
		return true
	}
	// 连续失败 3 次后熔断 30s，冷却结束后放行一次探测请求。
	return time.Since(s.lastFailureAt) >= 30*time.Second
}

func (s *studioProviderState) reportQueryResult(ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		s.consecutiveFail = 0
		s.lastFailureAt = time.Time{}
		return
	}
	s.consecutiveFail++
	s.lastFailureAt = time.Now()
}

// LoadStudioUserDomains 根据当前环境配置挂载/卸载 Studio 外部站点业务域。
// 并发安全：先在锁外构造全部新 Provider，再在单次写锁内一次性替换所有 ledger: 域，不会出现半空窗口。
// 未配置 DSN 时零网络、零查库、零注册表写锁（除非此前挂载过 ledger: 域需要卸载）。
var studioLedgerMounted bool

func LoadStudioUserDomains(ctx context.Context) {
	dsn := strings.TrimSpace(os.Getenv("APIDUO_STUDIO_DB_DSN"))
	if dsn == "" {
		userDomainRegistry.RLock()
		hasMounted := studioLedgerMounted
		userDomainRegistry.RUnlock()
		if !hasMounted {
			return
		}
		userDomainRegistry.Lock()
		for id := range userDomainRegistry.providers {
			if strings.HasPrefix(id, "ledger:") {
				delete(userDomainRegistry.providers, id)
			}
		}
		studioLedgerMounted = false
		userDomainRegistry.Unlock()
		return
	}

	db, err := studioExt.getDB()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sites, err := studioExt.listSites(ctx, db)
	if err != nil || len(sites) == 0 {
		return
	}
	newProviders := make(map[string]UserDomainProvider, len(sites))
	for _, st := range sites {
		prov := &studioSiteDomainProvider{site: st}
		newProviders[prov.domainID()] = prov
	}
	// 判断站点集合与展示配置是否完全一致（名称/图标/量纲/排序热更新也需同步，避免改名后仍显示旧名）
	userDomainRegistry.RLock()
	unchanged := studioLedgerMounted && len(newProviders) > 0
	if unchanged {
		count := 0
		for id, p := range userDomainRegistry.providers {
			if strings.HasPrefix(id, "ledger:") {
				np, ok := newProviders[id]
				if !ok {
					unchanged = false
					break
				}
				curSite, okCur := p.(*studioSiteDomainProvider)
				newSite, okNew := np.(*studioSiteDomainProvider)
				if !okCur || !okNew || curSite.site != newSite.site {
					unchanged = false
					break
				}
				count++
			}
		}
		if count != len(newProviders) {
			unchanged = false
		}
	}
	userDomainRegistry.RUnlock()
	if unchanged {
		return
	}

	userDomainRegistry.Lock()
	for id := range userDomainRegistry.providers {
		if strings.HasPrefix(id, "ledger:") {
			delete(userDomainRegistry.providers, id)
		}
	}
	for id, p := range newProviders {
		userDomainRegistry.providers[id] = p
	}
	studioLedgerMounted = true
	userDomainRegistry.Unlock()
}

func parseDBTimeString(s string) sql.NullTime {
	s = strings.TrimSpace(s)
	if s == "" || s == "<nil>" {
		return sql.NullTime{}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999", "2006-01-02 15:04:05", "2006-01-02T15:04:05Z", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return sql.NullTime{Time: t, Valid: true}
		}
	}
	return sql.NullTime{}
}

func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate key")
}
