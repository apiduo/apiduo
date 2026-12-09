package model

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 上游把成片地址放在 adaptor 配置没覆盖的位置时，任务仍是 SUCCESS 但前端
// 拿不到地址（卡片只有一行「已成功」）。这里锁住几个真实见过的形状。
func TestApiduoResultURLFromData(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "ark task object",
			raw:  `{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://cdn.example/v.mp4"}}`,
			want: "https://cdn.example/v.mp4",
		},
		{
			name: "flat video_url",
			raw:  `{"video_url":"https://cdn.example/v.mp4"}`,
			want: "https://cdn.example/v.mp4",
		},
		{
			name: "openai image async list",
			raw:  `{"data":[{"url":"https://cdn.example/i.png"}]}`,
			want: "https://cdn.example/i.png",
		},
		{
			name: "data uri stays",
			raw:  `{"video_url":"data:video/mp4;base64,AAAA"}`,
			want: "data:video/mp4;base64,AAAA",
		},
		// 失败回包里 error.message 是文案，不能当播放地址。
		{
			name: "failure envelope has no url",
			raw:  `{"status":"failed","error":{"message":"upstream reported failure"}}`,
			want: "",
		},
		{
			name: "empty object",
			raw:  `{}`,
			want: "",
		},
		{
			name: "invalid json",
			raw:  `not json`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := apiduoResultURLFromData(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("apiduoResultURLFromData(%s) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// PrivateData.ResultURL 优先：轮询已经写好了就不要用兜底覆盖它。
func TestGetResultURLPrefersPrivateData(t *testing.T) {
	task := &Task{
		FailReason:  "unused",
		Data:        json.RawMessage(`{"content":{"video_url":"https://fallback.example/v.mp4"}}`),
		PrivateData: TaskPrivateData{ResultURL: "https://polled.example/v.mp4"},
	}
	if got := task.GetResultURL(); got != "https://polled.example/v.mp4" {
		t.Fatalf("GetResultURL() = %q, want the polled URL", got)
	}
}

func setupTaskResultURLTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "task_result_url.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}))

	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
}

func createCASImageTask(t *testing.T, url string) *Task {
	t.Helper()
	task := &Task{
		TaskID:    "task_cas",
		UserId:    1,
		ChannelId: 7,
		Action:    constant.TaskActionImageGeneration,
		Status:    TaskStatusSuccess,
		Quota:     1234,
	}
	task.PrivateData.ResultURL = url
	task.PrivateData.PluginState = json.RawMessage(`{"stage":"done"}`)
	task.Data = []byte(`{"data":[{"url":"` + url + `"}]}`)
	require.NoError(t, DB.Create(task).Error)
	return task
}

// 条件更新只替换交付 URL，其它成员必须原样保留。
func TestCompareAndSwapImageTaskResultURLOtherMembersSurvive(t *testing.T) {
	setupTaskResultURLTestDB(t)
	require.Equal(t, common.DatabaseTypeSQLite, common.MainDatabaseType())
	task := createCASImageTask(t, "https://upstream.example/a.png")

	won, err := CompareAndSwapImageTaskResultURL(
		context.Background(), task.ID, 7, "https://upstream.example/a.png", "https://cdn.example/a.png")
	require.NoError(t, err)
	require.True(t, won)

	var stored Task
	require.NoError(t, DB.First(&stored, task.ID).Error)
	require.Equal(t, "https://cdn.example/a.png", stored.PrivateData.ResultURL)
	require.JSONEq(t, `{"stage":"done"}`, string(stored.PrivateData.PluginState))
	require.Equal(t, 1234, stored.Quota)
	require.Equal(t, string(task.Data), string(stored.Data))
}

func TestCompareAndSwapImageTaskResultURLRejectsMismatch(t *testing.T) {
	setupTaskResultURLTestDB(t)
	task := createCASImageTask(t, "https://upstream.example/a.png")

	won, err := CompareAndSwapImageTaskResultURL(
		context.Background(), task.ID, 7, "https://upstream.example/other.png", "https://cdn.example/a.png")
	require.NoError(t, err)
	require.False(t, won)

	var stored Task
	require.NoError(t, DB.First(&stored, task.ID).Error)
	require.Equal(t, "https://upstream.example/a.png", stored.PrivateData.ResultURL)
}

// 渠道不匹配、非成功状态都不该被这一条 SQL 改到。
func TestCompareAndSwapImageTaskResultURLRequiresSuccessImageAndChannel(t *testing.T) {
	setupTaskResultURLTestDB(t)
	task := createCASImageTask(t, "https://upstream.example/a.png")

	won, err := CompareAndSwapImageTaskResultURL(
		context.Background(), task.ID, 8, "https://upstream.example/a.png", "https://cdn.example/a.png")
	require.NoError(t, err)
	require.False(t, won, "渠道不匹配时不应更新")

	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).
		UpdateColumn("status", TaskStatusFailure).Error)
	won, err = CompareAndSwapImageTaskResultURL(
		context.Background(), task.ID, 7, "https://upstream.example/a.png", "https://cdn.example/a.png")
	require.NoError(t, err)
	require.False(t, won, "非成功任务不应被改写")
}
