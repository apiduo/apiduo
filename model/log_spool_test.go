package model

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type faultingSpoolFile struct {
	logSpoolFile
	writeLimit  int
	writeErr    error
	truncateErr error
}

func (f *faultingSpoolFile) Write(payload []byte) (int, error) {
	n, err := f.logSpoolFile.Write(payload[:min(f.writeLimit, len(payload))])
	if err != nil {
		return n, err
	}
	return n, f.writeErr
}

func (f *faultingSpoolFile) Truncate(size int64) error {
	if f.truncateErr != nil {
		return f.truncateErr
	}
	return f.logSpoolFile.Truncate(size)
}

func TestLogSpoolAppendRollback(t *testing.T) {
	const confirmed = "{\"user_id\":1}\n"
	const previous = "{\"user_id\":2}\n"
	const payload = "{\"user_id\":3}\n{\"user_id\":4}\n"
	for _, tc := range []struct {
		name                        string
		limit                       int
		writeErr, truncateErr, want error
	}{
		{"partial", 1, syscall.ENOSPC, nil, syscall.ENOSPC},
		{"short without error", 1, nil, nil, io.ErrShortWrite},
		{"full with error", len(payload), syscall.ENOSPC, nil, syscall.ENOSPC},
		{"cannot truncate", 1, syscall.ENOSPC, syscall.EIO, syscall.ENOSPC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			spool, err := newLogSpool(dir, 0)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, spool.Close()) })
			name, offset, err := spool.Append([]byte(confirmed))
			require.NoError(t, err)
			require.NoError(t, spool.Confirm(name, offset))
			_, _, err = spool.Append([]byte(previous))
			require.NoError(t, err)
			original := spool.file
			spool.file = &faultingSpoolFile{original, tc.limit, tc.writeErr, tc.truncateErr}
			failedName, failedOffset, err := spool.Append([]byte(payload))
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, failedName)
			assert.Zero(t, failedOffset)
			before, err := os.ReadFile(filepath.Join(dir, name))
			require.NoError(t, err)
			if tc.truncateErr == nil {
				require.Equal(t, confirmed+previous, string(before))
				spool.file = original
			} else {
				require.Equal(t, confirmed+previous+"{", string(before))
				_, err = original.Write([]byte("x"))
				require.ErrorIs(t, err, os.ErrClosed)
			}
			next, end, err := spool.Append([]byte(payload))
			require.NoError(t, err)
			if tc.truncateErr == nil {
				assert.Equal(t, name, next)
				assert.EqualValues(t, len(confirmed+previous+payload), end)
			} else {
				assert.Greater(t, next, name)
				assert.EqualValues(t, len(payload), end)
			}
			require.NoError(t, spool.Close())
			reopened, err := newLogSpool(dir, 0)
			require.NoError(t, err)
			var ids []int
			last, lastOffset, err := reopened.ForEachPending(func(line []byte) error {
				var row Log
				if err := common.Unmarshal(line, &row); err != nil {
					return err
				}
				ids = append(ids, row.UserId)
				return nil
			})
			require.NoError(t, err)
			assert.Equal(t, []int{2, 3, 4}, ids)
			assert.Equal(t, next, last)
			assert.Equal(t, end, lastOffset)
		})
	}
}

func TestLogWriterPartialSpoolWriteThenTrim(t *testing.T) {
	dir := t.TempDir()
	w := newTestLogWriter(t, dir, 1)
	w.inserter = &adversarialInserter{insertErr: errors.New("offline")}
	file, offset, err := w.spool.Append([]byte("{}\n"))
	require.NoError(t, err)
	require.NoError(t, w.spool.Confirm(file, offset))
	original := w.spool.file
	w.spool.file = &faultingSpoolFile{logSpoolFile: original, writeLimit: 1, writeErr: syscall.ENOSPC}
	var want []*Log
	for i := range 11 {
		row := &Log{UserId: i + 1, Type: LogTypeConsume, Quota: 100 + i}
		want = append(want, row)
		w.ch <- row
		w.flush(false)
	}
	require.True(t, w.spoolDirty)
	require.Equal(t, want, w.pending)
	w.spool.file = original
	w.retryAt = time.Time{}
	w.flush(false)
	require.False(t, w.spoolDirty)
	require.Empty(t, w.pending)
	require.True(t, w.spoolGap)
	require.NoError(t, w.spool.Close())

	restarted := newTestLogWriter(t, dir, 20)
	require.Equal(t, logSpoolMarker{File: file, Offset: offset}, restarted.spool.marker)
	inserted := &adversarialInserter{}
	restarted.inserter = inserted
	count, err := restarted.replay()
	require.NoError(t, err)
	require.EqualValues(t, len(want), count)
	require.Equal(t, [][]*Log{want}, inserted.rows)
}

func TestLogSpoolClockRollback(t *testing.T) {
	previous := logSpoolNow
	t.Cleanup(func() { logSpoolNow = previous })
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	logSpoolNow = func() time.Time { return now }
	dir := t.TempDir()
	s, err := newLogSpool(dir, 1)
	require.NoError(t, err)
	a, offset, err := s.Append([]byte("a\n"))
	require.NoError(t, err)
	require.NoError(t, s.Confirm(a, offset))
	now = now.Add(-24 * time.Hour)
	b, end, err := s.Append([]byte("b\n"))
	require.NoError(t, err)
	require.Greater(t, b, a)
	require.NoError(t, s.Close())
	s, err = newLogSpool(dir, 1)
	require.NoError(t, err)
	defer s.Close()
	c, last, err := s.Append([]byte("c\n"))
	require.NoError(t, err)
	require.Greater(t, c, b)
	var seen []string
	_, _, err = s.ForEachPending(func(line []byte) error { seen = append(seen, string(line)); return nil })
	require.NoError(t, err)
	require.Equal(t, []string{"b", "c"}, seen)
	require.NoError(t, s.Confirm(b, end))
	require.NoError(t, s.Confirm(b, end))
	require.Error(t, s.Confirm(a, offset))
	require.Error(t, s.Confirm(b, end-1))
	require.Equal(t, logSpoolMarker{File: b, Offset: end}, s.marker)
	require.FileExists(t, filepath.Join(dir, c))
	require.NoError(t, s.Confirm(c, last))
	files, err := s.listFilesLocked()
	require.NoError(t, err)
	assert.Equal(t, []string{c}, files)
}

func TestLogSpoolLegacyFilenameRotation(t *testing.T) {
	dir := t.TempDir()
	previous := "logspool-z.jsonl"
	require.NoError(t, os.WriteFile(filepath.Join(dir, previous), []byte("old\n"), 0600))
	s, err := newLogSpool(dir, 1)
	require.NoError(t, err)
	require.NoError(t, s.Confirm(previous, 4))
	var width int
	var names []string
	for i := range 20 {
		if i == 10 {
			require.NoError(t, s.Close())
			s, err = newLogSpool(dir, 1)
			require.NoError(t, err)
		}
		next, _, err := s.Append([]byte("x\n"))
		require.NoError(t, err)
		if i == 0 {
			width = len(next)
		}
		require.Len(t, next, width)
		require.Greater(t, next, previous)
		previous = next
		names = append(names, next)
	}
	require.NoError(t, s.Confirm(names[8], 2))
	files, err := s.listFilesLocked()
	require.NoError(t, err)
	assert.Equal(t, names[8:], files)
	n := 0
	last, end, err := s.ForEachPending(func(line []byte) error { assert.Equal(t, "x", string(line)); n++; return nil })
	require.NoError(t, err)
	require.Equal(t, 11, n)
	require.NoError(t, s.Confirm(last, end))
	require.NoError(t, s.Close())
}
