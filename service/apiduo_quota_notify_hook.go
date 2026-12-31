package service

// quotaNotifyAsyncWrap wraps low-balance reminder closures right before they are handed
// to gopool.Go. By default it returns the closure unchanged (zero overhead, identical behavior).
// Tests replace it to track exact goroutine completion (sync Add before scheduling, Done in
// closure defer), eliminating sleep-based global races without duplicating production logic.
var quotaNotifyAsyncWrap = func(fn func()) func() { return fn }
