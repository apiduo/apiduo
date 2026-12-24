package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var (
	lifecycleScanOnce                     sync.Once
	lifecycleScanCtx, lifecycleScanCancel = context.WithCancel(context.Background())
	lifecycleScanStopped                  = make(chan struct{})
)

func StartModelLifecycleIdleScanTask() {
	lifecycleScanOnce.Do(func() {
		go runModelLifecycleIdleScanTask(lifecycleScanCtx)
	})
}

func runModelLifecycleIdleScanTask(ctx context.Context) {
	defer close(lifecycleScanStopped)
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			timer.Reset(time.Hour)
		}
		_, _, at, ready := model.GetModelLifecycleScanStatus()
		if ready && time.Since(time.Unix(at, 0)) < 24*time.Hour {
			continue
		}
		result, err := model.RunModelLifecycleIdleScan(ctx)
		if err != nil {
			common.SysError(common.LogText("model lifecycle scan failed: %v", err))
			continue
		}
		common.SysLog(common.LogText("model lifecycle scan: %+v", result))
	}
}

func StopModelLifecycleIdleScanTask() {
	lifecycleScanCancel()
	lifecycleScanOnce.Do(func() { close(lifecycleScanStopped) })
	select {
	case <-lifecycleScanStopped:
	case <-time.After(5 * time.Second):
		common.SysError(common.LogText("model lifecycle scan shutdown timed out"))
	}
}
