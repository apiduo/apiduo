package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	codingLeaderPoll    = 5 * time.Second
	codingLeaderRenew   = 20 * time.Second
	codingLeaderTimeout = 4 * time.Second
)

var codingLeader codingMaintenanceCoordinator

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
		"leader": holder, "locked_until": o.until, "is_leader": active && o.local != nil && o.local.Err() == nil,
	}}
}

type codingMaintenanceCoordinator struct {
	once               sync.Once
	shutdown           context.CancelFunc
	stopped            chan struct{}
	owner              string
	run                func(context.Context, func())
	status             atomic.Pointer[codingLeaderObservation]
	lease              model.CodingPlanMaintenanceLease
	term               context.Context
	cancel             context.CancelFunc
	done               chan struct{}
	watchdog           *time.Timer
	lastSeen, lastWarn time.Time
}

func StartCodingPlanGateMaintenanceTask() {
	codingLeader.start(common.NodeName, runCodingPlanWorkers)
}

func (c *codingMaintenanceCoordinator) start(node string, run func(context.Context, func())) {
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
					if unavailable, rebuilt := model.TakeCodingPlanGateCounters(); unavailable+rebuilt > 0 {
						common.SysLog(common.LogText("Coding Plan gate node=%s coding_gate_unavailable=%d rebuilt=%d", c.owner, unavailable, rebuilt))
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}()
		<-ready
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

// 选举与续期独立于慢任务。每个任期只有一组 worker，退出后才主动释放或再次竞选。
func (c *codingMaintenanceCoordinator) poll(parent context.Context, started func()) time.Duration {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, codingLeaderTimeout)
	defer cancel()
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
		started()
		if c.noLeaderWarning(start) {
			common.SysError(common.LogText("WARN Coding Plan maintenance has no leader node=%s ttl=%s error=%v", c.owner, model.CodingPlanMaintenanceTTL, err))
		}
		return codingLeaderPoll
	}
	c.lastSeen = start
	if !ok {
		c.status.Store(&codingLeaderObservation{holder: lease.LockedBy, until: lease.LockedUntil})
		started()
		return min(codingLeaderPoll, time.Duration(lease.ExpiresIn)*time.Second)
	}
	c.lease = lease
	term, stop := context.WithCancel(parent)
	c.term, c.cancel = term, stop
	c.watchdog = time.AfterFunc(time.Duration(lease.ExpiresIn)*time.Second-2*codingLeaderTimeout, stop)
	c.status.Store(&codingLeaderObservation{lease.LockedBy, lease.LockedUntil, term})
	common.SysLog(common.LogText("Coding Plan maintenance lease acquired owner=%s previous=%s takeover=%t ttl=%s", c.owner, previous, previous != "", model.CodingPlanMaintenanceTTL))
	c.done = make(chan struct{})
	go func() {
		defer close(c.done)
		defer started()
		c.run(term, started)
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
