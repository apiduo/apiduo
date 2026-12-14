package dto

import (
	"strings"
	"testing"
	"time"
)

func validAdvancedAsyncConfig() *AdvancedAsyncConfig {
	return &AdvancedAsyncConfig{
		IncomingPaths: []string{"/v1/video/generations"},
		Submit: AdvancedAsyncSubmit{
			UpstreamPath: "/v1/video_generation",
			Auth:         &AdvancedCustomRouteAuth{Type: "header", Name: "Authorization", Value: "Bearer {api_key}"},
		},
		Query: AdvancedAsyncQuery{UpstreamPath: "/v1/query/video_generation"},
		Fields: AdvancedAsyncFields{
			TaskIDPath:    []string{"task_id"},
			StatusPath:    []string{"status"},
			ResultURLPath: []string{"video_url"},
		},
	}
}

func TestAdvancedAsyncValidateAppliesDefaults(t *testing.T) {
	config := validAdvancedAsyncConfig()
	if err := config.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if config.Submit.Method != "POST" {
		t.Fatalf("submit method = %q, want POST", config.Submit.Method)
	}
	if config.Submit.ContentType != AdvancedAsyncContentTypeJSON {
		t.Fatalf("content type = %q, want json", config.Submit.ContentType)
	}
	if config.Query.Method != "GET" {
		t.Fatalf("query method = %q, want GET", config.Query.Method)
	}
	if config.Query.TaskIDParam != "task_id" {
		t.Fatalf("task id param = %q, want task_id", config.Query.TaskIDParam)
	}
	if config.Query.TaskIDLocation != AdvancedAsyncTaskIDQuery {
		t.Fatalf("task id location = %q, want query", config.Query.TaskIDLocation)
	}
}

func TestAdvancedAsyncTaskIDCandidatesHonorPriority(t *testing.T) {
	cases := []struct {
		name   string
		fields AdvancedAsyncFields
		want   [][]string
	}{
		{
			"the list wins over the single path",
			AdvancedAsyncFields{TaskIDPath: []string{"legacy"}, TaskIDPaths: [][]string{{"id"}, {"task_id"}}},
			[][]string{{"id"}, {"task_id"}},
		},
		{
			"the single path fills in when no list is declared",
			AdvancedAsyncFields{TaskIDPath: []string{"data", "task_id"}},
			[][]string{{"data", "task_id"}},
		},
		{
			"an empty entry is dropped instead of reading the whole reply",
			AdvancedAsyncFields{TaskIDPath: []string{"task_id"}, TaskIDPaths: [][]string{{}, {"id"}}},
			[][]string{{"id"}},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := testCase.fields.TaskIDCandidates()
			if len(got) != len(testCase.want) {
				t.Fatalf("candidates = %v, want %v", got, testCase.want)
			}
			for index := range got {
				if strings.Join(got[index], ".") != strings.Join(testCase.want[index], ".") {
					t.Fatalf("candidate %d = %v, want %v", index, got[index], testCase.want[index])
				}
			}
		})
	}
}

func TestAdvancedAsyncValidateAcceptsTaskIDPathList(t *testing.T) {
	config := validAdvancedAsyncConfig()
	config.Fields.TaskIDPath = nil
	config.Fields.TaskIDPaths = [][]string{{"id"}, {"task_id"}}
	if err := config.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	config.Fields.TaskIDPaths = append(config.Fields.TaskIDPaths, nil)
	if err := config.Validate(); err == nil {
		t.Fatal("an empty alternative must be rejected at save time")
	}
}

func TestAdvancedAsyncValidateRejectsIncompleteConfig(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*AdvancedAsyncConfig)
	}{
		{"no task id path", func(c *AdvancedAsyncConfig) { c.Fields.TaskIDPath = nil }},
		{"no status path", func(c *AdvancedAsyncConfig) { c.Fields.StatusPath = nil }},
		{"bad status map", func(c *AdvancedAsyncConfig) { c.Fields.StatusMap = map[string]string{"done": "DONE"} }},
		{"bad incoming path", func(c *AdvancedAsyncConfig) { c.IncomingPaths = []string{"v1/video"} }},
		{"bad submit method", func(c *AdvancedAsyncConfig) { c.Submit.Method = "DELETE" }},
		{"bad content type", func(c *AdvancedAsyncConfig) { c.Submit.ContentType = "xml" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			config := validAdvancedAsyncConfig()
			testCase.mutate(config)
			if err := config.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestAdvancedAsyncPathLocationRequiresPlaceholder(t *testing.T) {
	config := validAdvancedAsyncConfig()
	config.Query.TaskIDLocation = AdvancedAsyncTaskIDPath
	if err := config.Validate(); err == nil {
		t.Fatal("expected error when path location has no {task_id}")
	}
	config.Query.UpstreamPath = "/v1/tasks/{task_id}"
	if err := config.Validate(); err != nil {
		t.Fatalf("validate with placeholder: %v", err)
	}
}

func TestSupportsIncomingPath(t *testing.T) {
	config := validAdvancedAsyncConfig()
	if !config.SupportsIncomingPath("/v1/video/generations") {
		t.Fatal("expected incoming path to match")
	}
	if config.SupportsIncomingPath("/v1/chat/completions") {
		t.Fatal("unexpected match")
	}
	var nilConfig *AdvancedAsyncConfig
	if nilConfig.SupportsIncomingPath("/v1/video/generations") {
		t.Fatal("nil config must not match")
	}
}

func TestSupportsIncomingPathMatchesModelTemplate(t *testing.T) {
	config := validAdvancedAsyncConfig()
	config.IncomingPaths = []string{"/v1beta/models/{model}:generateContent"}
	if !config.SupportsIncomingPath("/v1beta/models/gemini-2.5-flash:generateContent") {
		t.Fatal("expected {model} template to match")
	}
	if !config.SupportsIncomingPath("/v1beta/models/gemini-2.5-flash:streamGenerateContent") {
		t.Fatal("expected stream equivalence")
	}
	if config.SupportsIncomingPath("/v1beta/models/a/b:generateContent") {
		t.Fatal("model segment must not contain a slash")
	}
}

func TestLookupAdvancedAsyncPath(t *testing.T) {
	payload := map[string]any{
		"data": map[string]any{
			"tasks": []any{map[string]any{"id": "abc", "state": "done"}},
		},
	}
	value, ok := LookupAdvancedAsyncPath(payload, []string{"data", "tasks", "0", "id"})
	if !ok || value != "abc" {
		t.Fatalf("lookup = %v, %v", value, ok)
	}
	if _, ok := LookupAdvancedAsyncPath(payload, []string{"data", "tasks", "3", "id"}); ok {
		t.Fatal("out of range index must not resolve")
	}
	if _, ok := LookupAdvancedAsyncPath(payload, []string{"missing"}); ok {
		t.Fatal("missing key must not resolve")
	}
}

func TestNormalizeAdvancedAsyncStatus(t *testing.T) {
	fields := AdvancedAsyncFields{StatusMap: map[string]string{"FINISHED_VENDOR": "SUCCESS"}}
	cases := map[string]string{
		"FINISHED_VENDOR": "SUCCESS",
		"succeeded":       "SUCCESS",
		"running":         "IN_PROGRESS",
		"queued":          "QUEUED",
		"failed":          "FAILURE",
		"something-else":  "UNKNOWN",
		"":                "UNKNOWN",
	}
	for input, want := range cases {
		if got := fields.NormalizeAdvancedAsyncStatus(input); got != want {
			t.Fatalf("normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

// 同步桥只认一条路径：同步的 Images 入口。多认一条，客户端的重试就会拿到
// 它没要求的形状；少认一条，配置打开了却永远不生效。
func TestSyncBridgeServesOnlyTheSynchronousImagesEntry(t *testing.T) {
	config := validAdvancedAsyncConfig()
	config.Protocol = AdvancedAsyncProtocolImages
	config.SyncBridge = &AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 60}

	if !config.SyncBridgeServes(AdvancedAsyncSyncImagesPath) {
		t.Fatal("the synchronous images entry must be served when the bridge is on")
	}
	for _, path := range []string{
		AdvancedAsyncSyncImagesPath + "/",
		AdvancedAsyncSyncImagesEditsPath,
		"/async/v1/images/generations",
		"/v1/chat/completions",
		"",
	} {
		if config.SyncBridgeServes(path) {
			t.Fatalf("path %q must not be claimed by the bridge", path)
		}
	}

	config.SyncBridge.Enabled = false
	if config.SyncBridgeServes(AdvancedAsyncSyncImagesPath) {
		t.Fatal("a disabled bridge claims nothing")
	}

	config.SyncBridge.Enabled = true
	config.Protocol = AdvancedAsyncProtocolArk
	if config.SyncBridgeServes(AdvancedAsyncSyncImagesPath) {
		t.Fatal("a protocol whose client contract is a task object has no synchronous shape")
	}
}

// 8001 的客户端入口有两半：渠道自己发布的入站列表，与同步桥认领的同步
// Images 入口。ServesClientPath 是两者的唯一判定点，任何一半都不能漏。
func TestServesClientPathCoversBothEntries(t *testing.T) {
	config := validAdvancedAsyncConfig()
	config.IncomingPaths = []string{"/jimeng/v1/images/generations"}
	config.Protocol = AdvancedAsyncProtocolImages

	var nilConfig *AdvancedAsyncConfig
	if nilConfig.ServesClientPath("/jimeng/v1/images/generations") {
		t.Fatal("a nil config serves nothing")
	}
	if !config.ServesClientPath("/jimeng/v1/images/generations") {
		t.Fatal("an incoming_paths entry must be served")
	}
	if config.ServesClientPath(AdvancedAsyncSyncImagesPath) {
		t.Fatal("the synchronous images entry needs the bridge, not incoming_paths")
	}

	config.SyncBridge = &AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 60}
	if !config.ServesClientPath(AdvancedAsyncSyncImagesPath) {
		t.Fatal("the bridge must serve the synchronous images entry")
	}
	if config.ServesClientPath(AdvancedAsyncSyncImagesEditsPath) {
		t.Fatal("edits is outside both entries")
	}
}

// 桥的等待时长是两个来源的较小值：运营填的数字，与进程能承受的上限。
// 超过上限不报错而是夹住，因为配置已经写在库里的渠道不该在请求时炸掉。
func TestSyncBridgeWaitAndInterval(t *testing.T) {
	var missing *AdvancedAsyncConfig
	if got := missing.SyncBridgeWait(); got != 0 {
		t.Fatalf("nil config wait = %v, want 0", got)
	}

	config := validAdvancedAsyncConfig()
	if got := config.SyncBridgeWait(); got != 0 {
		t.Fatalf("config without a bridge wait = %v, want 0", got)
	}

	config.SyncBridge = &AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 60}
	if got := config.SyncBridgeWait(); got != 60*time.Second {
		t.Fatalf("wait = %v, want 60s", got)
	}
	config.SyncBridge.MaxWaitSeconds = AdvancedAsyncSyncBridgeMaxWaitSeconds + 1
	if got := config.SyncBridgeWait(); got != AdvancedAsyncSyncBridgeMaxWaitSeconds*time.Second {
		t.Fatalf("wait = %v, want the cap", got)
	}

	config.SyncBridge.PollIntervalMS = 0
	if got := config.SyncBridgePollInterval(); got != AdvancedAsyncSyncBridgeDefaultPollIntervalMS*time.Millisecond {
		t.Fatalf("interval = %v, want the default", got)
	}
	config.SyncBridge.PollIntervalMS = 1500
	if got := config.SyncBridgePollInterval(); got != 1500*time.Millisecond {
		t.Fatalf("interval = %v, want 1.5s", got)
	}
}

func TestAdvancedAsyncValidateSyncBridge(t *testing.T) {
	images := func() *AdvancedAsyncConfig {
		config := validAdvancedAsyncConfig()
		config.Protocol = AdvancedAsyncProtocolImages
		config.SyncBridge = &AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 60}
		return config
	}

	config := images()
	if err := config.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if config.SyncBridge.PollIntervalMS != AdvancedAsyncSyncBridgeDefaultPollIntervalMS {
		t.Fatalf("interval = %d, want the default", config.SyncBridge.PollIntervalMS)
	}

	otherProtocol := images()
	otherProtocol.Protocol = AdvancedAsyncProtocolCustom
	if err := otherProtocol.Validate(); err == nil || !strings.Contains(err.Error(), "images protocol") {
		t.Fatalf("custom protocol must reject the bridge, got %v", err)
	}

	noWait := images()
	noWait.SyncBridge.MaxWaitSeconds = 0
	if err := noWait.Validate(); err == nil || !strings.Contains(err.Error(), "max_wait_seconds") {
		t.Fatalf("a bridge without a wait budget must be rejected, got %v", err)
	}

	tooLong := images()
	tooLong.SyncBridge.MaxWaitSeconds = AdvancedAsyncSyncBridgeMaxWaitSeconds + 1
	if err := tooLong.Validate(); err == nil || !strings.Contains(err.Error(), "max_wait_seconds") {
		t.Fatalf("a wait above the cap must be rejected, got %v", err)
	}

	tooFast := images()
	tooFast.SyncBridge.PollIntervalMS = AdvancedAsyncSyncBridgeMinPollIntervalMS - 1
	if err := tooFast.Validate(); err == nil || !strings.Contains(err.Error(), "poll_interval_ms") {
		t.Fatalf("an interval below the floor must be rejected, got %v", err)
	}

	disabled := images()
	disabled.SyncBridge.Enabled = false
	if err := disabled.Validate(); err != nil {
		t.Fatalf("a disabled bridge keeps the rest of the config valid: %v", err)
	}
}

// TestIsEnabledAcceptsBuiltinUpstream 钉住「内置上游不靠 submit/query 判启用」。
//
// 这两段在内置模式下本来就是空的，只看它们会让一条配置完整的 8001 渠道在
// 保存时被拒：advanced_async is required for this channel type。
func TestIsEnabledAcceptsBuiltinUpstream(t *testing.T) {
	config := &AdvancedAsyncConfig{
		Upstream:      "mps",
		Protocol:      AdvancedAsyncProtocolImages,
		IncomingPaths: []string{"/async/v1/images/generations"},
	}
	if !config.IsEnabled() {
		t.Fatal("a built-in upstream channel must count as enabled")
	}
	if (&AdvancedAsyncConfig{}).IsEnabled() {
		t.Fatal("an empty config must not count as enabled")
	}
	if !(&AdvancedAsyncConfig{Submit: AdvancedAsyncSubmit{UpstreamPath: "/v1/x"}}).IsEnabled() {
		t.Fatal("a custom config must keep working")
	}
}
