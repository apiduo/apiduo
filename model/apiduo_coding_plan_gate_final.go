package model

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const codingGateCompareBudget = 250 * time.Millisecond

var codingGateFinalPages = 64

// Next 之前的分钟已经汇总。两个窗口分别维护 [Start[w], Next) 的正额桶数与金额。
// 最后一页留在内存里，每次尝试重新读，避免新请求不断使历史页失效。
type codingGateFinal struct {
	Rev, Next, Width   int64
	Start, Count, Used [2]int64
	Dense              *codingGateMinute `json:",omitempty"`
	LeaseAfter         int
	LeaseCounts        map[int]int64 `json:",omitempty"`
}

// 单分钟聚合也超时时，按该分钟的 (reserved_at,id) 继续，不反复提交相同的 GROUP BY。
type codingGateMinute struct {
	Start, At, Amount int64
	Id                int
	Limit             int `json:",omitempty"`
}

func (m *codingGateMinute) shrink() {
	if m.Limit == 0 {
		m.Limit = 1000
	}
	m.Limit = max(1, m.Limit/2)
}

func (m *codingGateMinute) readPage(ctx context.Context, g *codingGateSnapshot) (bool, error) {
	var rows []struct {
		Id                 int
		ReservedAt, Amount int64
	}
	limit := m.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	err := g.sub.windowRows(DB.WithContext(ctx)).
		Select("id, reserved_at, CASE WHEN status='reserved' THEN reserved_quota ELSE settled_quota END AS amount").
		Where("reserved_at >= ? AND reserved_at < ? AND (reserved_at > ? OR id > ?)", m.At, m.Start+60, m.At, m.Id).
		Order("reserved_at,id").Limit(limit).Find(&rows).Error
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.Amount > math.MaxInt64-m.Amount {
			return false, errors.New("Coding Plan window quota overflow")
		}
		m.Amount += max(0, r.Amount)
		m.At, m.Id = r.ReservedAt, r.Id
	}
	return len(rows) < limit, nil
}

type codingGateTotals struct {
	codingGateFinal
	seats  map[int]int64
	leases int64
}

func (g *codingGateSnapshot) windowStarts() [2]int64 {
	return [2]int64{codingWindowFirstSecond(g.now-g.durations[0]) / 60, codingWindowFirstSecond(g.now-g.durations[1]) / 60}
}

// 新准入通常只改尾页。只有连续的事务内补偿日志才能证明已汇总区间未变；缺口、回退或旧桶调整均重算。
func (f *codingGateFinal) reusable(ctx context.Context, g *codingGateSnapshot, c *CodingPlanGateCheck) (bool, error) {
	if f.Next == 0 && f.LeaseAfter == 0 || f.Width <= 0 || f.Width > 500 {
		return false, nil
	}
	rev := g.sub.CodingWindowRev
	starts := g.windowStarts()
	if rev < f.Rev || starts[0] < f.Start[0] || starts[1] < f.Start[1] {
		return false, nil
	}
	if rev != f.Rev {
		f.LeaseAfter, f.LeaseCounts = 0, nil
		if f.Dense != nil {
			f.Dense = &codingGateMinute{Start: f.Dense.Start, At: f.Dense.Start}
		}
	}
	for cursor := f.Rev; cursor < rev; {
		var events []CodingPlanGateCompensation
		if err := DB.WithContext(ctx).Select("kind", "window_rev", "window_bucket").
			Where("user_subscription_id = ? AND window_rev > ? AND window_rev <= ? AND "+codingGateTrustedPayload(), g.sub.Id, cursor, rev).
			Order("window_rev").Limit(500).Find(&events).Error; err != nil {
			return false, err
		}
		if len(events) == 0 {
			return false, nil
		}
		for _, e := range events {
			if e.WindowRev != cursor+1 {
				return false, nil
			}
			switch e.Kind {
			case gateSyncWindow, gateReleaseAll:
				if e.WindowBucket >= f.Start[1] && e.WindowBucket < f.Next {
					return false, nil
				}
			case gateAdvanceRevision, gateReleaseConcurrency:
			default:
				return false, nil
			}
			cursor = e.WindowRev
		}
		if cursor < rev {
			f.Rev = cursor
			if saved, err := c.saveFinal(*f); err != nil || !saved {
				return false, err
			}
		}
	}
	return true, nil
}

func (c *CodingPlanGateCheck) saveFinal(f codingGateFinal) (bool, error) {
	raw, err := common.Marshal(f)
	if err != nil {
		return false, err
	}
	c.FinalState = string(raw)
	return c.checkpoint("final")
}

func (v *codingGateVerifier) aggregateGate(ctx context.Context, c *CodingPlanGateCheck, g *codingGateSnapshot) (*codingGateTotals, error) {
	var f codingGateFinal
	if c.FinalState != "" {
		if err := common.UnmarshalJsonStr(c.FinalState, &f); err != nil {
			return nil, err
		}
	}
	ok, err := f.reusable(ctx, g, c)
	if err != nil {
		return nil, err
	}
	first, last, err := g.bucketRange(ctx)
	if err != nil {
		return nil, err
	}
	starts := g.windowStarts()
	if !ok {
		f = codingGateFinal{Start: starts, Next: first, Width: 500}
	}
	f.Rev = g.sub.CodingWindowRev
	// 边界滚动时仅扣除已汇总且刚滑出的分钟。回拨则由 reusable 拒绝旧前缀。
	for range codingGateFinalPages {
		w := -1
		for i, start := range starts {
			if f.Start[i] < min(start, f.Next) {
				w = i
				break
			}
			f.Start[i] = start
		}
		from := max(f.Next, first)
		end := min(last+1, from+f.Width)
		if from < last {
			end = min(last, end)
		}
		if w >= 0 {
			from = f.Start[w]
			end = min(starts[w], f.Next, from+f.Width)
		}
		if from >= end || last == 0 && w < 0 {
			break
		}
		var rows []codingWindowTotal
		if f.Dense != nil && f.Dense.Start == from*60 {
			end = from + 1
			done, err := f.Dense.readPage(ctx, g)
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
					f.Dense.shrink()
					_, saveErr := c.saveFinal(f)
					return nil, errors.Join(err, saveErr)
				}
				return nil, err
			}
			if !done {
				if saved, err := c.saveFinal(f); err != nil || !saved {
					return nil, err
				}
				continue
			}
			if f.Dense.Amount > 0 {
				rows = []codingWindowTotal{{Start: f.Dense.Start, Amount: f.Dense.Amount}}
			}
			f.Dense = nil
		} else {
			rows, err = g.buckets(ctx, from*60, end*60, int(end-from))
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
					if end-from > 1 {
						f.Width = (end - from) / 2
					} else {
						f.Dense = &codingGateMinute{Start: from * 60, At: from * 60}
					}
					if _, saveErr := c.saveFinal(f); saveErr != nil {
						return nil, saveErr
					}
				}
				return nil, err
			}
		}
		v.FinalPages++
		for _, r := range rows {
			if w >= 0 {
				f.Used[w] -= r.Amount
				f.Count[w]--
				continue
			}
			for i, start := range starts {
				if r.Start/60 < start {
					continue
				}
				if r.Amount > math.MaxInt64-f.Used[i] {
					return nil, errors.New("Coding Plan window quota overflow")
				}
				f.Used[i] += r.Amount
				f.Count[i]++
			}
		}
		if w >= 0 {
			f.Start[w] = end
		} else {
			f.Next = end
			if end > last {
				break
			}
		}
		if saved, err := c.saveFinal(f); err != nil || !saved {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if f.Start != starts || last > 0 && f.Next <= last {
		return nil, nil
	}
	// 租约覆盖全部代际。正常并发一页即可，超大历史积压按主键续扫，版本变化时只丢弃租约部分。
	if f.LeaseCounts == nil {
		f.LeaseCounts = make(map[int]int64)
	}
	const leasePage = 1000
	for range codingGateFinalPages {
		var rows []struct{ Id, SeatId int }
		err := g.reservations().WithContext(ctx).Model(&CodingPlanReservation{}).Select("id", "seat_id").
			Where("id > ?", f.LeaseAfter).Order("id").Limit(leasePage).Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			f.LeaseCounts[row.SeatId]++
			f.LeaseAfter = row.Id
		}
		if len(rows) < leasePage {
			totals := &codingGateTotals{codingGateFinal: f, seats: f.LeaseCounts}
			for _, count := range f.LeaseCounts {
				totals.leases += count
			}
			return totals, nil
		}
		if saved, err := c.saveFinal(f); err != nil || !saved {
			return nil, err
		}
	}
	return nil, nil
}
