package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Find 释放结果集后再查渠道，日志库和主库共用一个连接时也能前进。
func streamAdminSQLLogs(ctx context.Context, tx *gorm.DB, role int, allowTrace bool, fn func(*Log) error) error {
	const pageSize = 256
	var cursor *Log
	for {
		q := tx.Session(&gorm.Session{}).Model(&Log{}).Omit("content", "channel_name", "task_event_key")
		if cursor != nil {
			q = q.Where("(logs.created_at < ? OR (logs.created_at = ? AND logs.id < ?))", cursor.CreatedAt, cursor.CreatedAt, cursor.Id)
		}
		var logs []*Log
		if err := q.Order("logs.created_at desc, logs.id desc").Limit(pageSize).Find(&logs).Error; err != nil {
			return err
		}
		if len(logs) == 0 {
			return nil
		}
		last := *logs[len(logs)-1]
		cursor = &last
		names := make(map[int]string)
		ids := make([]int, 0, len(logs))
		for _, row := range logs {
			if _, ok := names[row.ChannelId]; row.ChannelId != 0 && !ok {
				ids = append(ids, row.ChannelId)
				names[row.ChannelId] = ""
			}
		}
		if len(ids) > 0 {
			var channels []struct {
				Id   int
				Name string
			}
			if err := DB.WithContext(ctx).Table("channels").Select("id", "name").Where("id IN ?", ids).Find(&channels).Error; err != nil {
				return err
			}
			for _, ch := range channels {
				names[ch.Id] = ch.Name
			}
		}
		if role >= common.RoleRootUser {
			FormatRootLogs(logs)
		} else {
			FormatAdminLogsForViewer(logs, allowTrace)
		}
		for _, row := range logs {
			row.ChannelName = names[row.ChannelId]
			if err := fn(row); err != nil {
				return err
			}
		}
		if len(logs) < pageSize {
			return nil
		}
	}
}
