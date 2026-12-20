package model

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const codingGateCandidatePage = 200

var codingGateCursor codingGateScan

// 每个扫描器只缓存一页。未尝试的尾部优先于下一页，失败的订阅下一圈再试。
type codingGateScan struct {
	atomic.Int64
	mu         sync.Mutex
	db         *gorm.DB
	pending    []int
	after, end int64
	width      int
}

func (s *codingGateScan) advance(id int) {
	s.pending = s.pending[1:]
	s.after = int64(id)
	if len(s.pending) == 0 {
		s.after = s.end
	}
	s.Store(s.after)
}

func (s *codingGateScan) candidates(ctx context.Context, limit int) ([]int, error) {
	start := s.Load()
	if s.db != DB || start != s.after {
		s.pending = nil
		s.width = 0
	}
	if len(s.pending) == 0 {
		if s.width == 0 {
			s.width = codingGateCandidatePage
		}
		page, end, err := codingGateCandidates(ctx, start, s.width)
		if err == nil && len(page) == 0 && end == 0 && start != 0 {
			s.Store(0)
			start = 0
			page, end, err = codingGateCandidates(ctx, 0, s.width)
		}
		s.db, s.pending, s.after, s.end = DB, page, start, end
		if len(page) == 0 && err == nil {
			s.Store(end)
		}
		if err != nil {
			if len(page) == 0 {
				s.width = max(1, s.width/2)
			}
			return nil, err
		}
		s.width = codingGateCandidatePage
	}
	if len(s.pending) == limit && s.end == 0 {
		s.end = int64(s.pending[limit-1])
	}
	return s.pending[:min(len(s.pending), limit)], nil
}

// 四路都只取索引上接下来的 200 条（重复 sid 也占预算）。只能越过所有路都已覆盖的区间。
// 购买快照不会随取消、到期或席位归档关闭。额外三路覆盖禁用后的在途、未决和跨轮检查。
func codingGateCandidates(ctx context.Context, after int64, width int) ([]int, int64, error) {
	db := DB.WithContext(ctx)
	streams := []*gorm.DB{
		db.Model(&UserSubscription{}).Select("id AS sid, 0 AS source").Where("coding_enabled = ? AND id > ?", true, after),
		db.Model(&CodingPlanReservation{}).Select("user_subscription_id AS sid, 1 AS source").Where("status = ? AND user_subscription_id > ?", CodingReservationStatusReserved, after),
		db.Model(&CodingPlanGateCompensation{}).Select("user_subscription_id AS sid, 2 AS source").Where("resolved_at = 0 AND user_subscription_id > ?", after),
		db.Model(&CodingPlanGateCheck{}).Select("user_subscription_id AS sid, 3 AS source").Where("user_subscription_id > ?", after),
	}
	var args []any
	for _, q := range streams {
		args = append(args, q.Order("sid").Limit(width))
	}
	var rows []struct{ Sid, Source int }
	err := db.Raw(`SELECT * FROM (?) a UNION ALL SELECT * FROM (?) b UNION ALL SELECT * FROM (?) c UNION ALL SELECT * FROM (?) d ORDER BY sid`, args...).Scan(&rows).Error
	if len(rows) == 0 {
		return nil, 0, err
	}
	var n [4]int
	var ids []int
	var end int64
	for _, row := range rows {
		if len(ids) == 0 || ids[len(ids)-1] != row.Sid {
			ids = append(ids, row.Sid)
		}
		n[row.Source]++
		if n[row.Source] == width || len(ids) == width {
			end = int64(row.Sid)
			break
		}
	}
	if err != nil {
		return ids, int64(ids[len(ids)-1]), err
	}
	// 探测失败也保留整页。下次直接逐个校验这批可能命中的订阅，不再重复失败的发现查询。
	var subs []UserSubscription
	if err := db.Select("id", "coding_window_generation", "coding_window_short_seconds", "coding_window_long_seconds").
		Where("id IN ? AND coding_gate_recovery = ?", ids, false).Order("id").Find(&subs).Error; err != nil {
		return ids, end, err
	}
	active, err := codingGateActiveSubscriptions(db, subs, (common.GetTimestamp()-3600)*1000, true)
	if err != nil {
		return ids, end, err
	}
	return slices.DeleteFunc(ids, func(id int) bool { return !active[id] }), end, nil
}

// 取当前代际最新一笔 settled，避免动态时间条件破坏索引范围。reserved 不限代际。
// 引导时调用方已经锁住整页。周期检查还要覆盖只剩检查点或非窗口补偿的订阅。
func codingGateActiveSubscriptions(db *gorm.DB, subs []UserSubscription, now int64, verify bool) (map[int]bool, error) {
	active := make(map[int]bool)
	if len(subs) == 0 {
		return active, nil
	}
	ids := make([]int, len(subs))
	cutoffs := make(map[int]int64, len(subs))
	for i, sub := range subs {
		ids[i] = sub.Id
		_, long := sub.CodingWindowSeconds()
		cutoffs[sub.Id] = now - long*1000
	}
	res := db.NamingStrategy.TableName("CodingPlanReservation")
	events := db.NamingStrategy.TableName("CodingPlanGateCompensation")
	settled := res + " r"
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		// 代际/状态分布倾斜时 MySQL 可能按 sid 扫整个历史再 filesort。
		settled += " FORCE INDEX (idx_cpr_sub_gen_status_reserved)"
	}
	fields := `s.id, (SELECT 1 FROM ` + res + ` r WHERE r.user_subscription_id=s.id AND r.status='reserved' LIMIT 1) AS reserved,
		(SELECT r.reserved_at FROM ` + settled + ` WHERE r.user_subscription_id=s.id AND r.window_generation=s.coding_window_generation AND r.status='settled' ORDER BY r.reserved_at DESC LIMIT 1) AS latest,
		(SELECT 1 FROM ` + events + ` e WHERE e.user_subscription_id=s.id AND e.resolved_at=0`
	var args []any
	if verify {
		fields += ` LIMIT 1) AS pending, (SELECT 1 FROM ` + db.NamingStrategy.TableName("CodingPlanGateCheck") + ` c WHERE c.user_subscription_id=s.id AND c.round_started_at>0 LIMIT 1) AS started`
	} else {
		fields += " AND (" + codingGateBlockingKind() + ") LIMIT 1) AS pending"
		args = append(args, codingGateNonWindowKinds)
	}
	var hits []struct {
		Id                         int
		Latest                     int64
		Reserved, Pending, Started bool
	}
	err := db.Table(db.NamingStrategy.TableName("UserSubscription")+" AS s").Select(fields, args...).Where("s.id IN ?", ids).Find(&hits).Error
	for _, hit := range hits {
		active[hit.Id] = hit.Reserved || hit.Pending || hit.Started || codingWindowCenter(codingWindowBucket(hit.Latest)) > cutoffs[hit.Id]
	}
	return active, err
}
