package model

import (
	"encoding/json"
	"strings"

	// APIDUO:task-image-artifact:BEGIN
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	// APIDUO:task-image-artifact:END
)

// apiduoResultURLFromData 从任务原始回包里找成片地址。
//
// 轮询器写 PrivateData.ResultURL 依赖 adaptor 的 result_url_path 命中；上游把
// 地址放在配置没覆盖到的位置时，任务照样是 SUCCESS，但前端拿不到地址 ——
// 卡片只显示「已成功」，没有播放器，用户以为没做成。
//
// 这里按几个常见形状兜底读一次（只读，不改 Data）：
//
//	{"content": {"video_url": "…"}}        方舟任务对象（hailuo / seedance）
//	{"video_url": "…"} / {"url": "…"}      各家自建形状
//	{"data": [{"url": "…"}]}               OpenAI 异步图像形状
//
// 只认 http(s) 与 data: 两种前缀：上游失败时回的是空串或错误文案，把
// "upstream reported failure" 当播放地址会让卡片渲染一个坏掉的 <video>。
func apiduoResultURLFromData(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return ""
	}
	candidates := []any{
		root["video_url"],
		root["url"],
		root["result_url"],
		root["output_url"],
	}
	if content, ok := root["content"].(map[string]any); ok {
		candidates = append(candidates, content["video_url"], content["url"])
	}
	if list, ok := root["data"].([]any); ok && len(list) > 0 {
		if first, ok := list[0].(map[string]any); ok {
			candidates = append(candidates, first["url"], first["video_url"])
		}
	}
	for _, candidate := range candidates {
		value, ok := candidate.(string)
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "data:") {
			return value
		}
	}
	return ""
}

// APIDUO:task-image-artifact:BEGIN
//
// CompareAndSwapImageTaskResultURL 只替换成功图片任务交付 URL 这一个字段。
//
// 为什么不整行写回：调用方手里是轮询开始时的任务快照，而同一行可能已被同步
// 桥、后台 poller 或本地 worker 推进过（进度、结算、插件状态）。用旧快照覆盖
// 整行会把那些字段一起回滚。这里要求「库里的值仍是那个上游地址」才更新，
// 既避免覆盖别人的写入，也让重复转存天然幂等。
//
// 三种主库的 JSON 方言不同，必须分别拼 SQL；条件里的 from 用二进制比较，
// 避免 MySQL 默认排序规则把大小写不同的 URL 当成同一个。
func CompareAndSwapImageTaskResultURL(
	ctx context.Context,
	id int64,
	channelID int,
	from string,
	to string,
) (bool, error) {
	if id <= 0 || channelID <= 0 || from == "" || to == "" || from == to {
		return false, nil
	}
	var matchURL, setURL string
	switch common.MainDatabaseType() {
	case common.DatabaseTypeSQLite:
		matchURL = "json_extract(private_data, '$.result_url') = ?"
		setURL = "json_set(private_data, '$.result_url', ?)"
	case common.DatabaseTypeMySQL:
		matchURL = "CAST(JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.result_url')) AS BINARY) = CAST(? AS BINARY)"
		setURL = "JSON_SET(private_data, '$.result_url', ?)"
	case common.DatabaseTypePostgreSQL:
		matchURL = "private_data->>'result_url' = ?"
		setURL = "CAST(jsonb_set(CAST(private_data AS jsonb), '{result_url}', to_jsonb(CAST(? AS text)), false) AS json)"
	default:
		return false, nil
	}

	result := DB.WithContext(ctx).
		Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).
		Model(&Task{}).
		Where("id = ? AND channel_id = ? AND status = ? AND action = ?",
			id, channelID, TaskStatusSuccess, constant.TaskActionImageGeneration).
		Where(matchURL, from).
		UpdateColumn("private_data", gorm.Expr(setURL, to))
	return result.RowsAffected > 0, result.Error
}

// APIDUO:task-image-artifact:END
