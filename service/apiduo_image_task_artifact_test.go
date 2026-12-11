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
	// APIDUO:task-image-artifact:BEGIN
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"strconv"
	"sync"
	"time"
	// APIDUO:task-image-artifact:END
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
	// APIDUO:task-image-artifact:BEGIN
	db := useProviderPluginDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.Task{})) })
	// APIDUO:task-image-artifact:END
	resetArtifactTargetHealth(t)
	allowLoopbackFetches(t)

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

// APIDUO:task-image-artifact:BEGIN
func TestPersistImageTaskResultURLSkipsPresignedURL(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	system_setting.GetArtifactStorageSetting().Targets[0].PublicBaseURL = ""
	original := fixture.cdn.URL + "/original.png"
	task := fixture.createTask(t, constant.TaskActionImageGeneration, original)
	updates := 0
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("count_task_updates", func(*gorm.DB) { updates++ }))

	PersistImageTaskResultURL(t.Context(), task)

	require.Equal(t, 1, fixture.storage.count())
	require.Zero(t, updates)
	require.Equal(t, original, reloadTask(t, task.ID).GetResultURL())
}

func TestPersistImageTaskResultURLRejectsErrorPage(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>upstream unavailable</html>"))
	}))
	defer server.Close()
	task := fixture.createTask(t, constant.TaskActionImageGeneration, server.URL)

	PersistImageTaskResultURL(t.Context(), task)

	require.Zero(t, fixture.storage.count())
	require.Equal(t, server.URL, reloadTask(t, task.ID).GetResultURL())
}

func TestPersistImageTaskResultURLHonorsMaxObjectBytes(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	system_setting.GetArtifactStorageSetting().MaxObjectBytes = 1 << 20
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, 2<<20))
	}))
	defer server.Close()
	task := fixture.createTask(t, constant.TaskActionImageGeneration, server.URL)
	target := ResolveArtifactStorageChainForChannelID(task.ChannelId).Targets[0]

	PersistImageTaskResultURL(t.Context(), task)

	require.Zero(t, fixture.storage.count())
	require.False(t, artifactTargetCoolingDown(target.healthKey))
	require.Equal(t, server.URL, reloadTask(t, task.ID).GetResultURL())
}

// 上限也约束下载：声明了 Content-Length 且超过目标上限时不读正文。
// 服务端写满声明长度即中断，客户端是否读到完整正文因此是可观测的。
func TestPersistImageTaskResultURLStopsReadingPastMaxObjectBytes(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	system_setting.GetArtifactStorageSetting().MaxObjectBytes = 1 << 20
	truncated := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(2<<20))
		if _, err := w.Write(make([]byte, 2<<20)); err != nil {
			truncated <- struct{}{}
		}
	}))
	defer server.Close()
	task := fixture.createTask(t, constant.TaskActionImageGeneration, server.URL)

	PersistImageTaskResultURL(t.Context(), task)

	select {
	case <-truncated:
	case <-time.After(3 * time.Second):
		t.Fatal("client read the whole body: the configured size limit did not bound the download")
	}
	require.Zero(t, fixture.storage.count(), "超限对象不得写入存储")
	require.Equal(t, server.URL, reloadTask(t, task.ID).GetResultURL())
}

// 首次取件失败就保留原链，不再发第二个请求：回退路径会绕过按目标配置的限读。
func TestPersistImageTaskResultURLDoesNotRetryAfterFetchFailure(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	system_setting.GetArtifactStorageSetting().MaxObjectBytes = 1 << 20
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "upstream hiccup", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	task := fixture.createTask(t, constant.TaskActionImageGeneration, server.URL)

	PersistImageTaskResultURL(t.Context(), task)

	require.Equal(t, int32(1), hits.Load(), "取件失败后不得重试")
	require.Zero(t, fixture.storage.count())
	require.Equal(t, server.URL, reloadTask(t, task.ID).GetResultURL())
}

func TestPollTaskOnceReturnsWhileImageStorageIsBlocked(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	started, release := make(chan struct{}), make(chan struct{})
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		fixture.storage.ServeHTTP(w, r)
	}))
	defer storage.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	pointStorageAt(t, storage.URL, "https://cdn.example.test")
	original := fixture.cdn.URL + "/result.png"
	task := fixture.createTask(t, constant.TaskActionImageGeneration, "")
	task.Status = model.TaskStatusInProgress
	require.NoError(t, model.DB.Save(task).Error)
	previous := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: original}}
	}
	defer func() { GetTaskAdaptorFunc = previous }()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- PollTaskOnce(ctx, task) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		unblock()
		<-done
		t.Fatal("poll waited for image storage")
	}
	require.Equal(t, original, task.GetResultURL())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("storage upload did not start")
	}
	require.Equal(t, original, reloadTask(t, task.ID).GetResultURL())
	unblock()
	require.Eventually(t, func() bool {
		fresh, found, err := model.GetByTaskId(task.UserId, task.TaskID)
		return err == nil && found && strings.HasPrefix(fresh.GetResultURL(), "https://cdn.example.test/images/")
	}, 2*time.Second, 10*time.Millisecond)
	require.Equal(t, original, task.GetResultURL())
}

// 转存协程拿到的是快照，不与正在被主干继续写入的 task 共享内存。
// 这条用例的作用在 `-race` 下：回源被挂住时，主协程持续写原对象的字段，
// 若快照是浅拷贝（共享 PrivateData 里的指针/map），竞态检测会报出来。
func TestPersistImageTaskResultURLSnapshotIsIsolated(t *testing.T) {
	fixture := newTaskArtifactFixture(t, `{"artifact_storage":{"enabled":true}}`)
	started, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes())
	}))
	defer upstream.Close()
	task := fixture.createTask(t, constant.TaskActionImageGeneration, upstream.URL)
	task.PrivateData.RequestPlugins = &model.TaskRequestPlugins{Instances: []string{"report"}}
	snapshot := *task

	done := make(chan struct{})
	go func() {
		defer close(done)
		PersistImageTaskResultURL(t.Context(), &snapshot)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("转存没有开始回源")
	}
	// 主干在转存进行中继续改原对象：这些写入不应与协程读到的快照交错。
	for i := range 200 {
		task.Progress = fmt.Sprintf("%d%%", i)
		task.PrivateData.PollFailures = i
		task.PrivateData.RequestPlugins.Instances = []string{fmt.Sprintf("report-%d", i)}
	}
	close(release)
	<-done
}

// APIDUO:task-image-artifact:END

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

// APIDUO:sync-bridge-artifact:BEGIN
// 同步桥靠这个标记决定「转存做完再返回」。值必须能穿过 WithDeadline 包装，
// 否则桥上加的标记会在预算 ctx 上丢掉，200 又变回上游链接。
func TestSyncBridgeArtifactWaitMarker(t *testing.T) {
	require.False(t, syncBridgeArtifactWait(context.Background()))

	marked := WithSyncBridgeArtifactWait(context.Background())
	require.True(t, syncBridgeArtifactWait(marked))
	_, hasDeadline := marked.Deadline()
	require.False(t, hasDeadline, "标记本身不应引入截止时间")

	timed, cancel := context.WithTimeout(marked, time.Second)
	defer cancel()
	require.True(t, syncBridgeArtifactWait(timed), "值必须穿过 WithTimeout/WithDeadline")
	_, hasDeadline = timed.Deadline()
	require.True(t, hasDeadline)
}

// APIDUO:sync-bridge-artifact:END
