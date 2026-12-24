package controller

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 首次失败待二次确认时任务状态还是进行中，但 Data 已含上游失败诊断：方舟查询也必须脱敏。
func TestApiduoArkTaskPayloadRedactsPendingFailureData(t *testing.T) {
	task := &model.Task{
		TaskID: "task_redact_pending",
		Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			PendingFailure:   "upstream failure",
			PendingFailureAt: 123,
		},
		Data: json.RawMessage(`{"status":"failure","error":{"message":"dial tcp 10.9.8.7:443: i/o timeout","host":"internal.example"}}`),
	}
	payload := apiduoArkTaskPayload(task)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "10.9.8.7")
	assert.NotContains(t, string(raw), "internal.example")
}

func TestApiduoArkTaskPayloadRedactsNetworkFailReason(t *testing.T) {
	task := &model.Task{
		TaskID:     "task_redact_failed",
		Status:     model.TaskStatusFailure,
		FailReason: `Post "https://secret.internal/v1": dial tcp 10.9.8.7:443: i/o timeout`,
	}
	payload := apiduoArkTaskPayload(task)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "10.9.8.7")
	assert.NotContains(t, string(raw), "secret.internal")
}
