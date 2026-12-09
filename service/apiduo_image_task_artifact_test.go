package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// taskArtifactFixture 搭好一条「渠道已开启转存 + 全局存储指向假 S3」的最小链路。
type taskArtifactFixture struct {
	channelID int
	cdn       *httptest.Server
	cdnHits   *atomic.Int32
	storage   *rewriteFakeS3
	seq       int
}

func newTaskArtifactFixture(t *testing.T, channelSettings string) *taskArtifactFixture {
	t.Helper()
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)
	allowLoopbackFetches(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}))

	imageBytes := pngBytes()
	hits := &atomic.Int32{}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(cdn.Close)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.test")

	channelID := createRewriteTestChannel(t, channelSettings)
	return &taskArtifactFixture{
		channelID: channelID,
		cdn:       cdn,
		cdnHits:   hits,
		storage:   storage,
	}
}

func (f *taskArtifactFixture) createTask(t *testing.T, action string, url string) *model.Task {
	t.Helper()
	f.seq++
	task := &model.Task{
		TaskID:    fmt.Sprintf("task_artifact_%d", f.seq),
		UserId:    1,
		ChannelId: f.channelID,
		Action:    action,
		Status:    model.TaskStatusSuccess,
	}
	task.PrivateData.ResultURL = url
	task.Data = []byte(`{"data":[{"url":"` + url + `"}]}`)
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

func reloadTask(t *testing.T, id int64) *model.Task {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.First(&task, id).Error)
	return &task
}

func TestPersistImageTaskResultURLStoresAndSwaps(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	task := fixture.createTask(t, constant.TaskActionImageGeneration, fixture.cdn.URL+"/upstream.png")

	PersistImageTaskResultURL(context.Background(), task)

	require.Equal(t, int32(1), fixture.cdnHits.Load(), "上游产物应当只下载一次")
	require.Equal(t, 1, fixture.storage.count(), "产物应当写入对象存储")

	stored := reloadTask(t, task.ID)
	require.True(t, strings.HasPrefix(stored.PrivateData.ResultURL, "https://cdn.example.test/images/"),
		"结果地址应当换成存储地址，实际：%s", stored.PrivateData.ResultURL)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), stored.Status)
	require.Contains(t, string(stored.Data), "upstream.png", "原始回包不应当被改写")
	require.True(t, strings.HasPrefix(task.PrivateData.ResultURL, "https://cdn.example.test/images/"),
		"条件更新赢下后内存对象应同步成存储地址")
}

func TestPersistImageTaskResultURLKeepsOriginalOnStorageFailure(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	fixture.storage.failStatus = http.StatusInternalServerError
	original := fixture.cdn.URL + "/upstream.png"
	task := fixture.createTask(t, constant.TaskActionImageGeneration, original)

	PersistImageTaskResultURL(context.Background(), task)

	stored := reloadTask(t, task.ID)
	require.Equal(t, original, stored.PrivateData.ResultURL, "存储失败必须保留上游原链")
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), stored.Status, "存储失败不能改变任务状态")
	require.Equal(t, original, task.PrivateData.ResultURL, "失败时内存对象保持原链")
}

func TestPersistImageTaskResultURLSkipsUnconfiguredChannel(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{}`)
	original := fixture.cdn.URL + "/upstream.png"
	task := fixture.createTask(t, constant.TaskActionImageGeneration, original)

	PersistImageTaskResultURL(context.Background(), task)

	require.Equal(t, int32(0), fixture.cdnHits.Load(), "渠道未 opt-in 时不应回源")
	require.Equal(t, 0, fixture.storage.count())
	require.Equal(t, original, reloadTask(t, task.ID).PrivateData.ResultURL)
}

func TestPersistImageTaskResultURLSkipsNonImageAndCovered(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)

	video := fixture.createTask(t, constant.TaskActionTextToVideo, fixture.cdn.URL+"/video.mp4")
	PersistImageTaskResultURL(context.Background(), video)
	require.Equal(t, int32(0), fixture.cdnHits.Load(), "视频任务不做全量回源")

	covered := fixture.createTask(t, constant.TaskActionImageGeneration,
		"https://cdn.example.test/response/already-stored.png")
	PersistImageTaskResultURL(context.Background(), covered)
	require.Equal(t, int32(0), fixture.cdnHits.Load(), "已在本桶的地址不该再下载一次")
	require.Equal(t, "https://cdn.example.test/response/already-stored.png", covered.PrivateData.ResultURL)
}
