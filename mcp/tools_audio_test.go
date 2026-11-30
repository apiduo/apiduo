package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// withNoPublicArtifactStorage 把全局存储关掉，保证预检测试不受运行环境
// （TASK_ARTIFACT_STORE_* 或已保存的 option）影响。
func withNoPublicArtifactStorage(t *testing.T) {
	t.Helper()
	setting := system_setting.GetArtifactStorageSetting()
	saved := *setting
	t.Cleanup(func() { *setting = saved })
	setting.Enabled = false
	setting.Targets = nil
}

func TestAudioSpeechStoresBytesAndReturnsURL(t *testing.T) {
	setupDB(t)
	seedProfile(t, "tts-1", "audio", 10)

	var gotPath string
	var gotBody map[string]any
	audio := []byte("ID3\x04\x00\x00\x00\x00\x00\x00")
	deps := toolTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(audio)
	})
	var storedKey, storedType string
	var storedData []byte
	deps.persistArtifact = func(_ context.Context, key, contentType string, data []byte) (string, error) {
		storedKey, storedType, storedData = key, contentType, append([]byte(nil), data...)
		return "https://cdn.test/mcp/audio/a.mp3", nil
	}

	res, out, err := deps.speech(toolTestContext(), nil, speechInput{
		Text: " 你好 ", Voice: "alloy", Format: "mp3",
	})
	if err != nil || res.IsError {
		t.Fatalf("语音合成失败: err=%v out=%+v", err, out)
	}
	if gotPath != "/v1/audio/speech" {
		t.Fatalf("路径 = %q，期望 /v1/audio/speech", gotPath)
	}
	if gotBody["model"] != "tts-1" || gotBody["input"] != "你好" {
		t.Fatalf("报文不对: %#v", gotBody)
	}
	if gotBody["voice"] != "alloy" || gotBody["response_format"] != "mp3" {
		t.Fatalf("音色/格式没有透传: %#v", gotBody)
	}
	if !strings.HasPrefix(storedKey, "mcp/audio/") || !strings.HasSuffix(storedKey, ".mp3") {
		t.Fatalf("对象键不对: %q", storedKey)
	}
	if storedType != "audio/mpeg" || string(storedData) != string(audio) {
		t.Fatalf("落存储内容不对: type=%q bytes=%d", storedType, len(storedData))
	}
	if out.AudioURL != "https://cdn.test/mcp/audio/a.mp3" || out.Format != "mp3" || out.Bytes != len(audio) {
		t.Fatalf("输出不对: %+v", out)
	}
	if text := resultText(t, res); !strings.Contains(text, out.AudioURL) {
		t.Fatalf("text 必须带可播放地址，实际 %q", text)
	}
	if len(res.Content) != 1 {
		t.Fatal("音频不应内联进结果：只该有一个 text content")
	}
}

func TestAudioSpeechStorageUnavailable(t *testing.T) {
	setupDB(t)
	seedProfile(t, "tts-1", "audio", 10)
	deps := toolTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3"))
	})
	deps.persistArtifact = func(context.Context, string, string, []byte) (string, error) {
		return "", service.ErrPublicArtifactStorageUnavailable
	}

	res, out, err := deps.speech(toolTestContext(), nil, speechInput{Text: "你好"})
	if err != nil {
		t.Fatalf("不应返回 transport 错误: %v", err)
	}
	if !res.IsError || out.Error == nil || out.Error.Code != CodeAudioStorageUnavailable {
		t.Fatalf("应回 AUDIO_STORAGE_UNAVAILABLE: %+v", out)
	}
	if out.Error.Retryable {
		t.Fatal("存储不可用不能标可重试：重试会再合成一次并计费")
	}
	if text := resultText(t, res); !strings.Contains(text, "对象存储") {
		t.Fatalf("应说明存储配置问题，实际 %q", text)
	}
}

func TestAudioSpeechPreflightWithoutPublicStorage(t *testing.T) {
	setupDB(t)
	withNoPublicArtifactStorage(t)
	seedProfile(t, "tts-1", "audio", 10)
	var calls atomic.Int64
	// 不注入 persist：走生产逻辑，全局存储默认未配置公开前缀。
	deps := toolTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("ID3"))
	})

	res, out, err := deps.speech(toolTestContext(), nil, speechInput{Text: "你好"})
	if err != nil {
		t.Fatalf("不应返回 transport 错误: %v", err)
	}
	if !res.IsError || out.Error == nil || out.Error.Code != CodeAudioStorageUnavailable {
		t.Fatalf("没有公开存储应直接拒绝: %+v", out)
	}
	if calls.Load() != 0 {
		t.Fatal("没有公开存储时不应出站：合成已计费，存不下就是白付")
	}
	if text := resultText(t, res); !strings.Contains(text, "未发起合成") {
		t.Fatalf("预检失败应说明没有出站，实际 %q", text)
	}
}

func TestAudioSpeechHonoursTextLimit(t *testing.T) {
	setupDB(t)
	if err := SaveProfile(&ModelProfile{
		ModelId: "tts-short", Kind: "audio", Enabled: true, Priority: 10,
		MaxPromptChars: intPtr(2),
	}); err != nil {
		t.Fatalf("保存声明失败: %v", err)
	}
	var calls atomic.Int64
	deps := toolTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("ID3"))
	})
	deps.persistArtifact = func(context.Context, string, string, []byte) (string, error) {
		return "https://cdn.test/a.mp3", nil
	}

	_, out, _ := deps.speech(toolTestContext(), nil, speechInput{Text: "三个字"})
	if out.Error == nil || out.Error.Code != CodePromptTooLong {
		t.Fatalf("超过声明上限应回 PROMPT_TOO_LONG: %+v", out)
	}
	if calls.Load() != 0 {
		t.Fatal("本地校验失败不应出站")
	}
}

func TestAudioSpeechJSONErrorIsNotStored(t *testing.T) {
	setupDB(t)
	seedProfile(t, "tts-1", "audio", 10)
	deps := toolTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error":{"message":"voice not supported","code":"invalid_request_error"}}`)
	})
	var stored atomic.Bool
	deps.persistArtifact = func(context.Context, string, string, []byte) (string, error) {
		stored.Store(true)
		return "https://cdn.test/a.mp3", nil
	}

	res, out, err := deps.speech(toolTestContext(), nil, speechInput{Text: "你好"})
	if err != nil {
		t.Fatalf("不应返回 transport 错误: %v", err)
	}
	if !res.IsError || out.Error == nil {
		t.Fatalf("200 + JSON error 应结构化失败: %+v", out)
	}
	if stored.Load() {
		t.Fatal("错误 JSON 不能当音频落存储")
	}
	if out.Error.Code == CodeInternal {
		t.Fatalf("上游错误不能落成 INTERNAL_ERROR: %+v", out.Error)
	}
}

func TestAudioExtensionAndContentType(t *testing.T) {
	if got := audioExtension("audio/wav; charset=binary", ""); got != "wav" {
		t.Fatalf("响应头应优先: %q", got)
	}
	if got := audioExtension("application/octet-stream", "mp3"); got != "mp3" {
		t.Fatalf("响应头不可用时应回落到请求格式: %q", got)
	}
	if got := audioContentType("application/octet-stream", "mp3"); got != "audio/mpeg" {
		t.Fatalf("octet-stream 应归一成 audio/mpeg: %q", got)
	}
	if got := audioContentType("", "wav"); got != "audio/wav" {
		t.Fatalf("空 Content-Type 应按扩展名补齐: %q", got)
	}
}

func TestAudioProfileValidation(t *testing.T) {
	setupDB(t)
	if err := SaveProfile(&ModelProfile{ModelId: "tts-async", Kind: "audio", Async: true, Enabled: true}); err == nil ||
		!strings.Contains(err.Error(), "不支持异步") {
		t.Fatalf("audio 声明异步应被拒，实际 %v", err)
	}
	one := 1
	if err := SaveProfile(&ModelProfile{ModelId: "tts-ref", Kind: "audio", MaxRefImages: &one, Enabled: true}); err == nil ||
		!strings.Contains(err.Error(), "参考图") {
		t.Fatalf("audio 声明参考图上限应被拒，实际 %v", err)
	}
	limit := 100
	if err := SaveProfile(&ModelProfile{ModelId: "tts-ok", Kind: "audio", MaxPromptChars: &limit, Enabled: true}); err != nil {
		t.Fatalf("audio 应允许声明文本上限: %v", err)
	}
}
