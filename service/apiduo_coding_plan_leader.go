package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	codingLeaderPoll     = 5 * time.Second
	codingLeaderRenew    = 20 * time.Second
	codingLeaderTimeout  = 4 * time.Second
	codingProbeTimeout   = 750 * time.Millisecond
	codingFailureLimit   = 2
	codingLeaderCooldown = time.Minute
)

var codingLeader codingMaintenanceCoordinator

type codingMaintenanceProgress struct {
	lastRebuildLog                      time.Time
	probe, ready, recovery, maintenance atomic.Int64
	initFailures                        atomic.Int32
}

type codingLeaderObservation struct {
	holder string
	until  int64
	local  context.Context
}

func (c *codingMaintenanceCoordinator) instanceExtra() map[string]any {
	o := c.status.Load()
	if o == nil {
		return nil
	}
	active := o.until > common.GetTimestamp()
	holder := o.holder
	if !active {
		holder = ""
	}
	return map[string]any{"coding_plan_maintenance": map[string]any{
		"last_redis_probe_at": c.progress.probe.Load(), "last_gate_ready_at": c.progress.ready.Load(),
		"last_gate_recovery_at": c.progress.recovery.Load(), "last_maintenance_at": c.progress.maintenance.Load(),
		"leader": holder, "locked_until": o.until, "is_leader": active && o.local != nil && o.local.Err() == nil,
	}}
}

type codingMaintenanceCoordinator struct {
	once                                        sync.Once
	shutdown                                    context.CancelFunc
	stopped                                     chan struct{}
	owner                                       string
	run                                         func(context.Context, *codingMaintenanceProgress)
	status                                      atomic.Pointer[codingLeaderObservation]
	lease                                       model.CodingPlanMaintenanceLease
	term                                        context.Context
	cancel                                      context.CancelFunc
	done                                        chan struct{}
	watchdog                                    *time.Timer
	lastSeen, lastWarn, lastProbeWarn, cooldown time.Time
	progress                                    codingMaintenanceProgress
	probe                                       func(context.Context) error
	failures                                    int
	registered                                  bool
}

func StartCodingPlanGateMaintenanceTask() {
	codingLeader.start(common.NodeName, runCodingPlanWorkers)
}

func (c *codingMaintenanceCoordinator) start(node string, run func(context.Context, *codingMaintenanceProgress)) {
	c.once.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		c.shutdown = cancel
		c.stopped = make(chan struct{})
		name := []rune(node)
		c.owner = fmt.Sprintf("%s-%s", string(name[:min(90, len(name))]), common.GetUUID())
		c.run = run
		ready := make(chan struct{})
		started := sync.OnceFunc(func() { close(ready) })
		go func() {
			defer close(c.stopped)
			defer c.stop()
			var lastLog time.Time
			for ctx.Err() == nil {
				wait := c.poll(ctx, started)
				if time.Since(lastLog) >= 30*time.Second {
					lastLog = time.Now()
					unavailable, rebuilt := model.TakeCodingPlanGateCounters()
					intentFailClosed := model.TakeCodingPlanIntentFailClosedCounter()
					if unavailable+rebuilt+intentFailClosed > 0 {
						common.SysLog(common.LogText("Coding Plan gate node=%s coding_gate_unavailable=%d intent_fail_closed=%d rebuilt=%d", c.owner, unavailable, intentFailClosed, rebuilt))
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}()
		select {
		case <-ready:
		case <-time.After(time.Second):
		}
	})
}

func StopCodingPlanMaintenance() {
	if codingLeader.shutdown == nil {
		return
	}
	codingLeader.shutdown()
	select {
	case <-codingLeader.stopped:
	case <-time.After(5 * time.Second):
		common.SysLog(common.LogText("Coding Plan maintenance stopping, lease will expire"))
	}
}

func (c *codingMaintenanceCoordinator) noLeaderWarning(now time.Time) bool {
	if c.lastSeen.IsZero() {
		c.lastSeen = now
	}
	if now.Sub(c.lastSeen) < model.CodingPlanMaintenanceTTL || now.Sub(c.lastWarn) < time.Minute {
		return false
	}
	c.lastWarn = now
	return true
}

func (c *codingMaintenanceCoordinator) checkCapability(ctx context.Context) error {
	if !common.RedisEnabled {
		required, err := model.CodingPlanRedisRegistered(ctx)
		if err != nil {
			return err
		}
		if common.GetEnvOrDefaultBool("CODING_PLAN_REQUIRE_REDIS", required) {
			return errors.New("Redis required but not configured")
		}
		return nil
	}
	if !c.registered {
		if err := model.RegisterCodingPlanRedis(ctx); err != nil {
			return err
		}
		c.registered = true
	}
	if common.RDB == nil {
		return errors.New("Redis client unavailable")
	}
	probe, cancel := context.WithTimeout(ctx, codingProbeTimeout)
	defer cancel()
	var err error
	if c.probe != nil {
		err = c.probe(probe)
	} else {
		err = common.RDB.Ping(probe).Err()
	}
	if err == nil {
		c.progress.probe.Store(common.GetTimestamp())
	}
	return err
}

func (c *codingMaintenanceCoordinator) observeLease(ctx context.Context, now time.Time) {
	lease, err := model.GetCodingPlanMaintenanceLease(ctx)
	if err == nil && lease.ExpiresIn > 0 {
		c.lastSeen = now
		c.status.Store(&codingLeaderObservation{holder: lease.LockedBy, until: lease.LockedUntil})
		return
	}
	c.status.Store(&codingLeaderObservation{})
	if c.noLeaderWarning(now) {
		common.SysError(common.LogText("WARN Coding Plan maintenance has no leader node=%s ttl=%s error=%v", c.owner, model.CodingPlanMaintenanceTTL, err))
	}
}

// 选举与续期独立于慢任务。每个任期只有一组 worker，退出后才主动释放或再次竞选。
func (c *codingMaintenanceCoordinator) poll(parent context.Context, started func()) time.Duration {
	defer started()
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, codingLeaderTimeout)
	defer cancel()
	if start.Before(c.cooldown) {
		c.observeLease(ctx, start)
		return codingLeaderPoll
	}
	err := c.checkCapability(ctx)
	if c.progress.initFailures.Load() >= codingFailureLimit {
		err = errors.New("repeated gate initialization failure")
		c.failures = codingFailureLimit
	}
	if err != nil {
		c.failures++
		if c.failures >= codingFailureLimit {
			if start.Sub(c.lastProbeWarn) >= time.Minute {
				common.SysError(common.LogText("WARN Coding Plan Redis capability lost node=%s leader=%t cooldown=%s error=%v", c.owner, c.cancel != nil, codingLeaderCooldown, err))
				c.lastProbeWarn = start
			}
			c.stop()
			c.failures = 0
			c.progress.initFailures.Store(0)
			c.cooldown = time.Now().Add(codingLeaderCooldown)
		}
		if c.cancel == nil {
			c.observeLease(ctx, start)
		}
		return codingLeaderPoll
	}
	c.failures = 0
	if c.cancel != nil {
		err := c.term.Err()
		if err == nil {
			err = c.lease.Renew(ctx)
		}
		if err == nil && c.term.Err() == nil && time.Since(start) < codingLeaderTimeout {
			c.watchdog.Reset(model.CodingPlanMaintenanceTTL - 2*codingLeaderTimeout)
			c.lastSeen = start
			c.status.Store(&codingLeaderObservation{c.owner, c.lease.LockedUntil, c.term})
			return codingLeaderRenew
		}
		c.cancel()
		c.status.Store(&codingLeaderObservation{})
		common.SysError(common.LogText("Coding Plan maintenance lease lost, renewal failed owner=%s ttl=%s error=%v", c.owner, model.CodingPlanMaintenanceTTL, err))
		c.stop()
		return codingLeaderPoll
	}
	lease, ok, previous, err := model.AcquireCodingPlanMaintenanceLease(ctx, c.owner)
	if err != nil || lease.ExpiresIn <= 0 || ctx.Err() != nil {
		c.status.Store(&codingLeaderObservation{})
		if c.noLeaderWarning(start) {
			common.SysError(common.LogText("WARN Coding Plan maintenance has no leader node=%s ttl=%s error=%v", c.owner, model.CodingPlanMaintenanceTTL, err))
		}
		return codingLeaderPoll
	}
	c.lastSeen = start
	if !ok {
		c.status.Store(&codingLeaderObservation{holder: lease.LockedBy, until: lease.LockedUntil})
		return min(codingLeaderPoll, time.Duration(lease.ExpiresIn)*time.Second)
	}
	c.progress.initFailures.Store(0)
	c.lease = lease
	term, stop := context.WithCancel(parent)
	c.term, c.cancel = term, stop
	c.watchdog = time.AfterFunc(time.Duration(lease.ExpiresIn)*time.Second-2*codingLeaderTimeout, stop)
	c.status.Store(&codingLeaderObservation{lease.LockedBy, lease.LockedUntil, term})
	common.SysLog(common.LogText("Coding Plan maintenance lease acquired owner=%s previous=%s takeover=%t ttl=%s", c.owner, previous, previous != "", model.CodingPlanMaintenanceTTL))
	c.done = make(chan struct{})
	go func() {
		defer close(c.done)
		c.run(term, &c.progress)
	}()
	return codingLeaderRenew
}

func (c *codingMaintenanceCoordinator) stop() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	c.watchdog.Stop()
	<-c.done
	c.cancel = nil
	c.status.Store(&codingLeaderObservation{})
	ctx, cancel := context.WithTimeout(context.Background(), codingLeaderTimeout)
	defer cancel()
	if err := c.lease.Release(ctx); err != nil {
		common.SysLog(common.LogText("Coding Plan maintenance release failed owner=%s error=%v", c.owner, err))
		return
	}
	common.SysLog(common.LogText("Coding Plan maintenance lease released owner=%s ttl=%s", c.owner, model.CodingPlanMaintenanceTTL))
}
