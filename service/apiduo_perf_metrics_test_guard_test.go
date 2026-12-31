package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
)

// Perf-metrics samples spawn background gopool goroutines that read common.RedisEnabled
// and common.RDB after a test finishes, racing with test cleanups that restore those
// package globals. Service unit tests never assert performance metrics, so disable the
// sampler at process start for this test binary only (zero production code impact).
func init() {
	if raw := config.GlobalConfig.Get("perf_metrics_setting"); raw != nil {
		if cfg, ok := raw.(*perf_metrics_setting.PerfMetricsSetting); ok {
			cfg.Enabled = false
		}
	}
	// Low-balance reminder closures run in gopool after settlement and read common.RedisEnabled
	// (hot-reloaded in production from options) plus model.DB, racing with test cleanups that swap
	// these package globals. Disable the process-wide gate for this test binary; the dedicated
	// TestQuotaNotify*/TestSubscriptionQuotaNotify* suites enable it locally under setupQuotaNotifyEnv
	// which awaits exact closure completion before restoring globals.
	common.QuotaRemindEnabled = false
}
