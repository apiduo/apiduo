package model

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	syncWriteSlots     = make(chan struct{}, 8)
	syncLogActive      atomic.Int64
	logReplayBlocked   atomic.Bool
	fallbackCorruption atomic.Bool
	fallbackMu         sync.Mutex
	fallbackWriter     *logFallback
	fallbackStopped    bool
)

// 超时后仍由实际写入者持有闸门，驱动晚返回也不会放大并发。
func boundedClickHouseWrite(write func(*gorm.DB) error) error {
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	ms := common.GetEnvOrDefault("LOG_SYNC_WRITE_TIMEOUT_MS", 3000)
	if ms <= 0 || ms > 60000 {
		ms = 3000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms)*time.Millisecond)
	defer cancel()
	slots := syncWriteSlots
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return errors.New("log write gate timeout")
	}
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"wait_for_async_insert": 1}))
	db := LOG_DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	result := make(chan error, 1)
	go func() {
		defer func() { <-slots }()
		result <- write(db)
	}()
	select {
	case err := <-result:
		if err != nil {
			return errors.New("log insert failed or unacknowledged")
		}
		return nil
	case <-ctx.Done():
		return errors.New("log insert timeout, outcome unknown")
	}
}

func writeClickHouseLog(log *Log) error {
	if log.CreatedAt == 0 {
		log.CreatedAt = common.GetTimestamp()
	}
	row := *log
	failure := boundedClickHouseWrite(func(db *gorm.DB) error { return db.Omit("task_event_key").Create(&row).Error })
	if failure == nil {
		return nil
	}
	payload, err := encodeLogBatch([]*Log{log})
	if err == nil {
		err = appendLogFallback(payload)
	}
	if err != nil {
		recordLogGap(log, "fallback persistence failed")
		common.SysError(common.LogText("log fallback persistence failed, possible loss (request_id=%q): %s", log.RequestId, err.Error()))
		return errors.Join(failure, err)
	}
	common.SysError(common.LogText("%s, persisted for replay (request_id=%q)", failure.Error(), log.RequestId))
	return nil
}

type logFallback struct {
	spool    *logSpool
	wake     chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
	pending  atomic.Bool
	closed   bool
	mu       sync.Mutex
	delivery sync.Mutex
	inserter logInserter
	dsn      string
}

// 在取得实例和完成本地追加之间持续持有写资格，关停必须等这一段结束。
func appendLogFallback(payload []byte) error {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	if fallbackStopped {
		return errors.New("log fallback is shutting down")
	}
	f, err := getLogFallbackLocked()
	if err != nil {
		return err
	}
	return f.append(payload)
}

func getLogFallback() (*logFallback, error) {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	return getLogFallbackLocked()
}

func getLogFallbackLocked() (*logFallback, error) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) || os.Getenv("LOG_SQL_DSN") == "" {
		return nil, errors.New("ClickHouse fallback is not configured")
	}
	if fallbackWriter != nil {
		return fallbackWriter, nil
	}
	base := common.GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", "data/log_spool")
	dir := common.GetEnvOrDefaultString("LOG_SYNC_FALLBACK_SPOOL_DIR", filepath.Join(base, "fallback"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	fallbackInfo, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	mainInfo, err := os.Stat(base)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && os.SameFile(fallbackInfo, mainInfo) {
		return nil, errors.New("fallback spool must be separate from writer spool")
	}
	spool, err := newLogSpool(dir, int64(common.GetEnvOrDefault("LOG_WRITER_SPOOL_MAX_MB", 64))<<20)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "fallback-corrupt-") {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".bin"):
			fallbackCorruption.Store(true)
			common.SysError(common.LogText("Unresolved log quarantine %q blocks billing and cleanup. Reconcile before renaming to .bin.resolved", name))
		case strings.HasSuffix(name, ".bin.resolved"):
			common.SysLog(common.LogText("Operator resolved log quarantine %q", name))
		}
	}
	f := &logFallback{spool: spool, wake: make(chan struct{}, 1), done: make(chan struct{}), dsn: os.Getenv("LOG_SQL_DSN")}
	f.pending.Store(true)
	fallbackWriter = f
	return f, nil
}

func (f *logFallback) append(payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("log fallback closed")
	}
	if _, _, err := f.spool.Append(payload); err != nil {
		return err
	}
	f.pending.Store(true)
	select {
	case f.wake <- struct{}{}:
	default:
	}
	return nil
}

func quarantineOverflow(row *Log, line []byte) error {
	common.SysError(common.LogText("log exceeds Int32 range, quarantining (request_id=%q)", row.RequestId))
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	f, err := getLogFallbackLocked()
	if err != nil {
		return err
	}
	if line == nil {
		line, err = common.Marshal(row)
		if err != nil {
			return err
		}
	}
	return f.quarantine(logSpoolMarker{File: "int32-overflow"}, line)
}

func (f *logFallback) quarantine(pos logSpoolMarker, line []byte) error {
	digest := sha256.Sum256(line)
	target := filepath.Join(f.spool.dir, fmt.Sprintf("fallback-corrupt-%x.bin", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%x", pos.File, pos.Offset, digest))))
	file, err := os.CreateTemp(f.spool.dir, ".quarantine-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = fmt.Fprintf(file, "file=%q offset=%d length=%d sha256=%x\n", pos.File, pos.Offset, len(line), digest)
	if err == nil {
		_, err = file.Write(line)
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), target); err != nil {
		return err
	}
	fallbackCorruption.Store(true)
	// 在确认越过损坏行之前，确保隔离文件的目录项已落盘。
	dir, err := os.Open(f.spool.dir)
	if err != nil {
		return err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return err
	}
	common.SysError(common.LogText("Corrupt fallback spool record isolated in %s, manual review required before billing or cleanup", target))
	return nil
}

// 只在读本地完整批次时与追加互斥，网络等待期间允许继续落盘。
func (f *logFallback) nextBatch() ([]*Log, logSpoolMarker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.spool
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := s.listFilesLocked()
	if err != nil {
		return nil, s.marker, err
	}
	for _, name := range files {
		if name < s.marker.File {
			continue
		}
		pos := logSpoolMarker{File: name}
		if name == s.marker.File {
			pos.Offset = s.marker.Offset
		}
		file, err := os.Open(filepath.Join(s.dir, name))
		if err != nil {
			return nil, pos, err
		}
		if _, err = file.Seek(pos.Offset, io.SeekStart); err != nil {
			file.Close()
			return nil, pos, err
		}
		start := pos.Offset
		reader := bufio.NewReader(file)
		var batch []*Log
		for range logWriterDefaultBatch {
			line, err := reader.ReadBytes('\n')
			if err == io.EOF && len(line) == 0 {
				break
			}
			if err != nil && err != io.EOF {
				file.Close()
				return nil, pos, err
			}
			var row *Log
			if err == io.EOF || len(bytes.TrimSpace(line)) != 0 && (common.Unmarshal(line, &row) != nil || row == nil || !row.fitsClickHouse()) {
				if err := f.quarantine(pos, line); err != nil {
					file.Close()
					return nil, pos, err
				}
				// 原始残尾和隔离目录均已同步，重试只能读到上一个完整行边界。
				if err == io.EOF {
					if err := os.Truncate(file.Name(), pos.Offset); err != nil {
						file.Close()
						return nil, pos, err
					}
					if name == s.name {
						s.written = pos.Offset
					}
					break
				}
			} else if row != nil {
				batch = append(batch, row)
			}
			pos.Offset += int64(len(line))
		}
		file.Close()
		if pos.Offset > start {
			return batch, pos, nil
		}
	}
	f.pending.Store(false)
	return nil, logSpoolMarker{}, nil
}

func (f *logFallback) drain(ctx context.Context) error {
	f.delivery.Lock()
	defer f.delivery.Unlock()
	for f.pending.Load() {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, end, err := f.nextBatch()
		if err != nil || end.File == "" {
			return err
		}
		if len(rows) > 0 {
			if f.inserter == nil {
				native, err := verifiedLogInserter(f.dsn)
				if err != nil {
					return err
				}
				f.inserter = native
			}
			batch, cancel := context.WithTimeout(ctx, logWriterFlushTimeout)
			err = f.inserter.Insert(batch, rows)
			cancel()
			if err != nil {
				closeErr := f.inserter.Close()
				f.inserter = nil
				return errors.Join(err, closeErr)
			}
		}
		if err = f.spool.Confirm(end.File, end.Offset); err != nil {
			return err
		}
	}
	return nil
}

func startLogFallback() error {
	fallbackMu.Lock()
	f, err := getLogFallbackLocked()
	if err != nil {
		fallbackMu.Unlock()
		return err
	}
	fallbackStopped = false
	if f.cancel != nil {
		fallbackMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	fallbackMu.Unlock()
	go func() {
		err := f.drain(ctx)
		defer close(f.done)
		delay := time.Second
		for {
			if err != nil {
				common.SysError(common.LogText("log fallback replay failed, retry scheduled: %s", err.Error()))
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
				delay = min(delay*2, 30*time.Second)
			} else {
				delay = time.Second
				select {
				case <-ctx.Done():
					return
				case <-f.wake:
				}
			}
			err = f.drain(ctx)
		}
	}()
	return nil
}

func stopLogFallback() (blocked bool) {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	f := fallbackWriter
	if f == nil {
		return false
	}
	defer fallbackCorruption.Store(false)
	if f.cancel != nil {
		f.cancel()
		<-f.done
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	blocked = f.pending.Load() || fallbackCorruption.Load()
	if f.inserter != nil {
		if err := f.inserter.Close(); err != nil {
			blocked = true
			common.SysError(common.LogText("fallback connection close failed: %s", err.Error()))
		}
	}
	if err := f.spool.Close(); err != nil {
		blocked = true
		common.SysError(common.LogText("log fallback close failed: %s", err.Error()))
	}
	fallbackWriter = nil
	return blocked
}
