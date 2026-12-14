package model

import (
	"strconv"
	"strings"
)

// FindUserIDsByKeyword 把「用户」关键词换成 user_id 集合，语义与用户管理页的
// SearchUsers 同源：username / email / display_name 子串匹配，纯数字额外按 id 精确匹配。
//
// 日志与任务表里只有 user_id（tasks 不存 username，logs 的 username 列在
// ClickHouse 上没法 join MySQL 的 users），所以按「用户在管理页搜索框里输入的东西」
// 筛日志时，先把关键词解析成 id 集合再走 user_id IN。
//
// limit 防止宽关键字把整张 users 表拉进 IN；命中超过 limit 时只取前 limit 个
// （日志筛选不是用户清单，够用即可）。返回空切片表示解析成功但没人匹配，调用方
// 应当据此给出空结果，而不是退化成「不过滤」。
func FindUserIDsByKeyword(keyword string, limit int) ([]int, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	query := DB.Unscoped().Model(&User{})
	cond := "username LIKE ? OR email LIKE ? OR display_name LIKE ?"
	like := "%" + keyword + "%"
	args := []any{like, like, like}
	if id, err := strconv.Atoi(keyword); err == nil {
		cond = "id = ? OR " + cond
		args = append([]any{id}, args...)
	}
	ids := make([]int, 0, limit)
	if err := query.Where("("+cond+")", args...).Limit(limit).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}
