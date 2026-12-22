package model

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var logSpoolNow = time.Now

type logSpoolFile interface {
	io.WriteCloser
	Truncate(int64) error
}

// logSpool persists a log batch on local disk before the batch is handed to the
// log database. A batch is appended here first and only confirmed after the
// database insert succeeds, so a crash or a restart replays the unfinished
// batch instead of losing it.
//
// The spool keeps at most one open file. When the active file would exceed
// maxSize the writer rotates to a new file; files older than the confirmed
// position are deleted after each confirmation. File names sort in creation
// order, so a lexical comparison is also a time comparison.
type logSpool struct {
	dir     string
	maxSize int64

	mu      sync.Mutex
	file    logSpoolFile
	name    string
	written int64
	marker  logSpoolMarker
}

const (
	logSpoolPrefix     = "logspool"
	logSpoolSuffix     = ".jsonl"
	logSpoolMarkerName = "logspool.offset"
	logSpoolDefaultMax = 64 << 20
	logSpoolScanBuffer = 1 << 20
)

// logSpoolMarker records how far the log database has accepted data. Everything
// at or after Offset in File is still unconfirmed and gets replayed on startup.
type logSpoolMarker struct {
	File   string `json:"file"`
	Offset int64  `json:"offset"`
}

func newLogSpool(dir string, maxSize int64) (*logSpool, error) {
	if maxSize <= 0 {
		maxSize = logSpoolDefaultMax
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	spool := &logSpool{dir: dir, maxSize: maxSize}
	markerPath := filepath.Join(dir, logSpoolMarkerName)
	data, err := os.ReadFile(markerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return spool, nil
		}
		return nil, err
	}
	// 仅损坏的 JSON 沿用全量重放。可解析但不能证明边界的 marker 留给人工核对。
	var raw common.RawMessage
	if common.Unmarshal(data, &raw) != nil {
		return spool, nil
	}
	var next struct {
		File   string `json:"file"`
		Offset *int64 `json:"offset"`
	}
	if common.Unmarshal(data, &next) != nil || next.Offset == nil || *next.Offset < 0 {
		return nil, fmt.Errorf("invalid log spool marker %s", markerPath)
	}
	nameOK, _ := regexp.MatchString(`^logspool-[a-zA-Z0-9_.~-]+\.jsonl$`, next.File)
	path := filepath.Join(dir, next.File)
	if !nameOK {
		return nil, fmt.Errorf("invalid log spool marker file %q", next.File)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || *next.Offset > info.Size() {
		return nil, fmt.Errorf("invalid log spool marker target %q at %d", next.File, *next.Offset)
	}
	if *next.Offset > 0 {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		var last [1]byte
		if _, err := file.ReadAt(last[:], *next.Offset-1); err != nil || last[0] != '\n' {
			return nil, fmt.Errorf("log spool marker %q at %d splits a record", next.File, *next.Offset)
		}
	}
	spool.marker = logSpoolMarker{File: next.File, Offset: *next.Offset}
	return spool, nil
}

// Append writes one encoded batch and returns the file it landed in together
// with the byte offset just past the batch, which is the position a caller may
// later confirm. The payload must end with a newline for every record.
func (s *logSpool) Append(payload []byte) (string, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(payload) == 0 {
		return s.name, s.written, nil
	}

	if s.file == nil || s.written+int64(len(payload)) > s.maxSize {
		if err := s.rotateLocked(); err != nil {
			return "", 0, err
		}
	}
	n, err := s.file.Write(payload)
	if n != len(payload) && err == nil {
		err = io.ErrShortWrite
	}
	if err != nil {
		// O_APPEND 总是从文件末尾写入。无法回退到完整批次边界时，隔离残尾并强制轮转。
		if truncateErr := s.file.Truncate(s.written); truncateErr != nil {
			err = errors.Join(err, truncateErr, s.file.Close())
			s.file, s.name, s.written = nil, "", 0
		}
		return "", 0, err
	}
	s.written += int64(len(payload))
	return s.name, s.written, nil
}

// Confirm advances the durable marker to name/offset and drops spool files that
// are fully behind it. A failed marker write leaves the previous marker in
// place, so the batch is replayed rather than lost.
func (s *logSpool) Confirm(name string, offset int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if name < s.marker.File || name == s.marker.File && offset < s.marker.Offset {
		return errors.New("refusing to move log spool marker backwards")
	}
	if s.marker.File == name && s.marker.Offset == offset {
		return nil
	}
	next := logSpoolMarker{File: name, Offset: offset}
	if err := s.writeMarkerLocked(next); err != nil {
		return err
	}
	s.marker = next
	s.cleanupLocked()
	return nil
}

// ForEachPending replays every record at or after the confirmed position and
// returns the position just past the last record it read successfully. The
// caller confirms that position once the records are stored.
func (s *logSpool) ForEachPending(fn func([]byte) error) (string, int64, error) {
	s.mu.Lock()
	files, err := s.listFilesLocked()
	marker := s.marker
	s.mu.Unlock()
	if err != nil {
		return "", 0, err
	}

	var (
		lastFile   string
		lastOffset int64
	)
	for _, name := range files {
		// Files older than the confirmed position are already stored and, once
		// rotated away, deleted. Skipping them also covers a marker that points
		// at a file the cleanup already removed.
		if marker.File != "" && name < marker.File {
			continue
		}
		start := int64(0)
		if name == marker.File {
			start = marker.Offset
		}
		size, err := replaySpoolFile(filepath.Join(s.dir, name), start, fn)
		if err != nil {
			return lastFile, lastOffset, err
		}
		lastFile, lastOffset = name, size
	}
	return lastFile, lastOffset, nil
}

// 失去目标探测能力时，连残尾也不能视为已经完成交接。
func (s *logSpool) requireConfirmed() error {
	files, err := s.listFilesLocked()
	if err != nil {
		return err
	}
	for _, name := range files {
		if name < s.marker.File {
			continue
		}
		info, err := os.Stat(filepath.Join(s.dir, name))
		if err != nil {
			return err
		}
		if info.Size() > 0 && (name != s.marker.File || info.Size() != s.marker.Offset) {
			return fmt.Errorf("log spool requires replay: %s", name)
		}
	}
	return nil
}

func (s *logSpool) rotateLocked() error {
	if s.file != nil {
		err := s.file.Close()
		s.file = nil
		if err != nil {
			return err
		}
	}
	files, err := s.listFilesLocked()
	if err != nil {
		return err
	}
	high := max(s.marker.File, s.name)
	if len(files) > 0 {
		high = max(high, files[len(files)-1])
	}
	const layout = "logspool-20060102T150405.000000000.jsonl"
	name := logSpoolNow().Format(layout)
	if name <= high {
		// 按文件中的墙上时间做无时区进位。非标准旧名追加后缀，绝不回到更小的位置。
		last, parseErr := time.Parse(layout, high)
		if parseErr == nil {
			name = last.Add(time.Nanosecond).Format(layout)
		}
		if name <= high {
			// 非标准旧名只扩展一次；之后递增固定宽度序号，重启从最大文件名续写。
			stem := strings.TrimSuffix(high, logSpoolSuffix)
			var seq uint64
			if i := strings.LastIndexByte(stem, '~'); i >= 0 && len(stem)-i == 21 {
				if n, e := strconv.ParseUint(stem[i+1:], 10, 64); e == nil {
					stem, seq = stem[:i], n
				}
			}
			if len(stem) > 228 {
				stem = logSpoolPrefix + "-~"
			}
			name = fmt.Sprintf("%s~%020d%s", stem, seq+1, logSpoolSuffix)
			if name <= high {
				return errors.New("cannot rotate log spool past legacy filename")
			}
		}
	}
	file, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	s.file, s.name, s.written = file, name, 0
	return nil
}

func (s *logSpool) writeMarkerLocked(next logSpoolMarker) error {
	data, err := common.Marshal(next)
	if err != nil {
		return err
	}
	markerPath := filepath.Join(s.dir, logSpoolMarkerName)
	tmpPath := markerPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, markerPath)
}

func (s *logSpool) cleanupLocked() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name >= s.marker.File {
			continue
		}
		if !strings.HasPrefix(name, logSpoolPrefix+"-") || !strings.HasSuffix(name, logSpoolSuffix) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, name))
	}
}

func (s *logSpool) listFilesLocked() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, logSpoolPrefix+"-") && strings.HasSuffix(name, logSpoolSuffix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (s *logSpool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

// replaySpoolFile reads newline-delimited records starting at start and returns
// the offset just past the last complete record it handed to fn.
func replaySpoolFile(path string, start int64, fn func([]byte) error) (int64, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return start, nil
		}
		return start, err
	}
	defer file.Close()

	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return start, err
		}
	}
	reader := bufio.NewReaderSize(file, logSpoolScanBuffer)
	offset := start
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 1 && line[0] == '\n' {
			offset++
		} else if len(line) > 1 {
			// A record without its trailing newline is a torn tail from a crash;
			// dropping it keeps the replay position on a record boundary.
			if line[len(line)-1] == '\n' {
				if err := fn(bytes.TrimSuffix(line, []byte("\n"))); err != nil {
					return offset, err
				}
				offset += int64(len(line))
			}
		}
		if readErr == io.EOF {
			return offset, nil
		}
		if readErr != nil {
			return offset, readErr
		}
	}
}

// 缺口与普通重放 marker 分离。只记录核对所需标识，不保存请求正文或凭据。
var logGapMu sync.Mutex

func logGapDirectories() []string {
	main := common.GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", "data/log_spool")
	return []string{main, common.GetEnvOrDefaultString("LOG_SYNC_FALLBACK_SPOOL_DIR", filepath.Join(main, "fallback"))}
}

func recordLogGap(row *Log, reason string) {
	logGapMu.Lock()
	defer logGapMu.Unlock()
	logReplayBlocked.Store(true)
	if row == nil {
		row = &Log{}
	}
	note := fmt.Sprintf("detected=%d created_at=%d user_id=%d type=%d quota=%d request_id=%q reason=%q\n", common.GetTimestamp(), row.CreatedAt, row.UserId, row.Type, row.Quota, row.RequestId, reason)
	if paths := writePendingLogGap("log-gap-"+common.GetUUID()+".pending", note); len(paths) > 0 {
		common.SysError(common.LogText("Log gap %v blocks billing and cleanup. Reconcile before renaming to .pending.resolved", paths))
	}
}

func writePendingLogGap(name, note string) []string {
	var paths []string
	for _, dir := range logGapDirectories() {
		path := filepath.Join(dir, name)
		if err := persistLogGap(dir, name, note); err != nil {
			common.SysError(common.LogText("Cannot persist log gap in %s: %s", dir, err.Error()))
			// 创建后写入或 Sync 失败也可能留下同一 UUID 的副本。
			if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
				paths = append(paths, path)
			}
			continue
		}
		return append(paths, path)
	}
	common.SysError(common.LogText("No writable log gap directory: %s", note))
	return nil
}

func resolveShutdownGaps(paths []string) {
	for _, path := range paths {
		if err := os.Rename(path, path+".resolved"); err != nil {
			logReplayBlocked.Store(true)
			common.SysError(common.LogText("Cannot resolve log writer shutdown gap: %s", err.Error()))
		}
	}
}

func persistLogGap(dir, name, note string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(note)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func restoreLogGaps() error {
	taskLogProducers.Lock()
	err := scanLogGapsLocked()
	saved := hasTaskCheckpointsLocked()
	taskLogProducers.Unlock()
	if err == nil && DB != nil && saved {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if checkErr := ReconcileTaskBillingCommits(ctx, 0, 1<<63-1); checkErr != nil {
			common.SysError(common.LogText("Task commit checks pending after restart: %s", checkErr.Error()))
		}
	}
	return err
}

func scanLogGapsLocked() error {
	logGapMu.Lock()
	defer logGapMu.Unlock()
	logReplayBlocked.Store(true)
	blocked := false
	var failures error
	for _, dir := range logGapDirectories() {
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("scan log gaps in %s: %w", dir, err))
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasPrefix(name, "log-gap-") {
				continue
			}
			if strings.HasSuffix(name, ".pending.resolved") {
				common.SysLog(common.LogText("Operator resolved log gap %s", name))
			} else if strings.HasSuffix(name, ".pending") {
				if strings.HasPrefix(name, taskCheckpointPrefix) {
					if file.Type().IsRegular() && loadTaskCheckpointLocked(filepath.Join(dir, name)) {
						continue
					}
					failures = errors.Join(failures, fmt.Errorf("invalid task receipt %s", filepath.Join(dir, name)))
				}
				blocked = true
				common.SysError(common.LogText("Unresolved log gap %s blocks billing and cleanup", filepath.Join(dir, name)))
			}
		}
	}
	logReplayBlocked.Store(blocked || failures != nil)
	return failures
}
