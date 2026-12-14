package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// apiduoLocalImageReplayProbe records what the fake upstream received.
type apiduoLocalImageReplayProbe struct {
	mu   sync.Mutex
	path string
	body string
}

func (p *apiduoLocalImageReplayProbe) record(r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.path = r.URL.Path
	p.body = string(raw)
}

func (p *apiduoLocalImageReplayProbe) received() (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path, p.body
}

// TestReplayLocalImageUsesImageProtocolPath pins the reason this function
// exists: an image-protocol channel must be reached through the address the
// adaptor builds, not the raw OpenAI Images path.
func TestReplayLocalImageUsesImageProtocolPath(t *testing.T) {
	probe := &apiduoLocalImageReplayProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Id:      49,
		Type:    58,
		Name:    "zenmux-banana",
		BaseURL: common.GetPointer(server.URL),
		Key:     "sk-test",
		Models:  "test-model",
		OtherSettings: `{
			"image_protocol": {"enabled": true, "upstream": "gemini"},
			"primary_endpoint": "/v1/images/generations",
			"advanced_custom": {"advanced_routes": [{
				"auth": {"name": "Authorization", "type": "header", "value": "Bearer {api_key}"},
				"converter": "none",
				"incoming_path": "/v1/images/generations",
				"upstream_path": ""
			}]}
		}`,
	}

	body := []byte(`{"model":"test-model","prompt":"a red apple","n":1}`)
	_, status, _, err := ReplayLocalImageForTask(
		context.Background(), channel, "sk-test", 0, "test-model", body,
	)
	if err == nil {
		t.Fatal("expected the upstream rejection to be reported")
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", status, http.StatusTooManyRequests)
	}
	path, sent := probe.received()
	wantPath := "/v1beta/models/test-model:generateContent"
	if path != wantPath {
		t.Fatalf("upstream path = %q, want %q", path, wantPath)
	}
	if !strings.Contains(sent, "contents") {
		t.Fatalf("upstream body is not the gemini shape: %s", sent)
	}
}

// TestReplayLocalImageKeepsOpenAIPathForPlainChannels guards the other half:
// a channel without an image protocol must still be replayed at the standard
// Images path.
func TestReplayLocalImageKeepsOpenAIPathForPlainChannels(t *testing.T) {
	probe := &apiduoLocalImageReplayProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad prompt"}}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Id:      1,
		Type:    1,
		Name:    "plain-openai",
		BaseURL: common.GetPointer(server.URL),
		Key:     "sk-test",
		Models:  "test-model",
	}

	body := []byte(`{"model":"test-model","prompt":"a red apple","n":1}`)
	_, status, _, err := ReplayLocalImageForTask(
		context.Background(), channel, "sk-test", 0, "test-model", body,
	)
	if err == nil {
		t.Fatal("expected the upstream rejection to be reported")
	}
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
	}
	path, _ := probe.received()
	if path != "/v1/images/generations" {
		t.Fatalf("upstream path = %q, want /v1/images/generations", path)
	}
}

// TestReplayLocalImageReturnsProductURL covers the success half: a plain
// channel answering with the standard Images body must yield its link.
func TestReplayLocalImageReturnsProductURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"url":"https://cdn.example.com/image.png"}]}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Id: 1, Type: 1, Name: "plain-openai", BaseURL: common.GetPointer(server.URL), Key: "sk-test", Models: "test-model",
	}
	body := []byte(`{"model":"test-model","prompt":"a red apple","n":1}`)
	url, status, _, err := ReplayLocalImageForTask(context.Background(), channel, "sk-test", 0, "test-model", body)
	if err != nil {
		t.Fatalf("replay failed: %v (status %d)", err, status)
	}
	if url != "https://cdn.example.com/image.png" {
		t.Fatalf("url = %q", url)
	}
}

// TestReplayLocalImageRejectsUnsafeProductURL keeps the guard the direct
// replay had: a link the task result will carry must be an absolute http(s)
// address without embedded credentials.
func TestReplayLocalImageRejectsUnsafeProductURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"url":"file:///etc/passwd"}]}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Id: 1, Type: 1, Name: "plain-openai", BaseURL: common.GetPointer(server.URL), Key: "sk-test", Models: "test-model",
	}
	body := []byte(`{"model":"test-model","prompt":"a red apple","n":1}`)
	if _, _, _, err := ReplayLocalImageForTask(context.Background(), channel, "sk-test", 0, "test-model", body); err == nil {
		t.Fatal("expected a non-http product url to be rejected")
	}
}
