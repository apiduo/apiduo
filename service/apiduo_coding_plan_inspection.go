package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type codingPlanMonitor struct {
	level                     string
	lastAlert, lastInspection time.Time
}

func (m *codingPlanMonitor) capacityAlert(now time.Time, stats model.CodingPlanRedisCapacity, err error) string {
	level := stats.Level()
	if err != nil {
		level = "unavailable"
	}
	if level == m.level && now.Sub(m.lastAlert) < 10*time.Minute {
		return ""
	}
	m.level = level
	if level == "" {
		return ""
	}
	m.lastAlert = now
	if err != nil {
		return common.LogText("WARN Coding Plan Redis INFO memory unavailable: %s", err.Error())
	}
	advice := ""
	if stats.Max < model.CodingPlanRedisMinMemory {
		advice = common.LogText(" Below 400 MiB (366d rebuild peak 193.47 MiB), restrict sales and size from the 512 MiB template.")
	}
	return common.LogText("%s Coding Plan Redis used_memory=%d maxmemory=%d usage=%.1f%% rss=%d peak=%d policy=%q. At capacity noeviction rejects gate writes.%s",
		level, stats.Used, stats.Max, 100*float64(stats.Used)/float64(stats.Max), stats.RSS, stats.Peak, stats.Policy, advice)
}

func legacyCompensationAlert(r model.LegacyCompensationReport) string {
	if r.Total == 0 {
		return ""
	}
	kinds, _ := common.Marshal(r.Kinds)
	return common.LogText("WARN Coding Plan gate unsupported compensation pending=%d subscriptions=%d kinds=%s null_kind=%d oldest=%d newest=%d. Drain old processes. Admission fails closed until automatic rebuild from SQL and verification.", r.Total, r.Subscriptions, kinds, r.NullKind, r.Oldest, r.Newest)
}

func (m *codingPlanMonitor) inspect(ctx context.Context) {
	now := time.Now()
	if common.RedisEnabled {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		stats, err := model.CheckCodingPlanRedisCapacity(probe)
		cancel()
		if line := m.capacityAlert(now, stats, err); line != "" {
			common.SysLog(line)
		}
	}
	if now.Sub(m.lastInspection) < 10*time.Minute {
		return
	}
	m.lastInspection = now
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if report, err := model.InspectCodingPlanGateLegacyCompensations(ctx); err != nil {
		common.SysLog(common.LogText("Coding Plan gate inspection failed: %s", err.Error()))
	} else if line := legacyCompensationAlert(report); line != "" {
		common.SysLog(line)
	}
	if pending, age, err := model.TaskBillingLogBacklog(ctx); err != nil {
		common.SysLog(common.LogText("Task billing log inspection failed: %s", err.Error()))
	} else if pending > 0 {
		common.SysLog(common.LogText("WARN Task billing log outbox pending=%d oldest_age=%ds", pending, age))
	}
}
