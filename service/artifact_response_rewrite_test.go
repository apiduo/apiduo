package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	// APIDUO:artifact-fetch:BEGIN
	"net"
	// APIDUO:artifact-fetch:END
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// rewriteFakeS3 accepts object writes and remembers them.
type rewriteFakeS3 struct {
	mu         sync.Mutex
	objects    map[string][]byte
	failStatus int
}

func (f *rewriteFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failStatus != 0 {
		w.WriteHeader(f.failStatus)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	_, key, found := strings.Cut(path, "/")
	if !found || r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.objects[key] = body
	w.Header().Set("ETag", `"etag"`)
	w.WriteHeader(http.StatusOK)
}

func (f *rewriteFakeS3) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

func setupRewriteTestDB(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "rewrite.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	previousDB := model.DB
	previousCache := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousCache
	})
}

func resetArtifactTargetHealth(t *testing.T) {
	t.Helper()
	artifactTargetHealth.mu.Lock()
	clear(artifactTargetHealth.failures)
	artifactTargetHealth.mu.Unlock()
	t.Cleanup(func() {
		artifactTargetHealth.mu.Lock()
		clear(artifactTargetHealth.failures)
		artifactTargetHealth.mu.Unlock()
	})
}

func withGlobalArtifactStorage(t *testing.T, mutate func(*system_setting.ArtifactStorageSetting)) {
	t.Helper()
	global := system_setting.GetArtifactStorageSetting()
	saved := *global
	t.Cleanup(func() { *global = saved })
	mutate(global)
}

// allowLoopbackFetches disables the private-address guard for tests that need to
// reach an httptest server. Tests asserting the guard must not call it.
func allowLoopbackFetches(t *testing.T) {
	t.Helper()
	previous := artifactFetchURLValidator
	// APIDUO:artifact-fetch:BEGIN
	previousClient := artifactFetchClient
	artifactFetchClient = &http.Client{Timeout: artifactRewriteTimeout, CheckRedirect: previousClient.CheckRedirect}
	t.Cleanup(func() { artifactFetchClient = previousClient })
	// APIDUO:artifact-fetch:END
	artifactFetchURLValidator = func(_ context.Context, raw string) (*url.URL, error) { return url.Parse(raw) }
	t.Cleanup(func() { artifactFetchURLValidator = previous })
}

// APIDUO:artifact-fetch:BEGIN
func TestArtifactFetchPinsIPAndValidatesRedirect(t *testing.T) {
	server := httptest.NewServer(http.RedirectHandler("http://127.0.0.1/private", http.StatusFound))
	defer server.Close()
	dialed := make(chan string, 2)
	client := newArtifactFetchClient(staticSSRFResolver{"cdn.test": {{IP: net.ParseIP("8.8.8.8")}}}, func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed <- address
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
	defer client.CloseIdleConnections()
	client.Transport.(*artifactFetchTransport).proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	_, err := client.Get("http://cdn.test/image")
	require.ErrorContains(t, err, "refusing to fetch private address")
	require.Len(t, dialed, 1)
	assert.Equal(t, "8.8.8.8:80", <-dialed)
}

func TestArtifactFetchProxyTunnelsToValidatedIP(t *testing.T) {
	targets, hosts := make(chan string, 1), make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		targets <- req.Host
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		origin, err := http.ReadRequest(rw.Reader)
		if err != nil {
			return
		}
		hosts <- origin.Host
		_, _ = io.WriteString(conn, "HTTP/1.1 204 No Content\r\n\r\n")
	}))
	defer proxy.Close()
	client := newArtifactFetchClient(staticSSRFResolver{
		"cdn.test":     {{IP: net.ParseIP("8.8.8.8")}},
		"private.test": {{IP: net.ParseIP("127.0.0.1")}},
	}, (&net.Dialer{}).DialContext)
	client.Transport.(*artifactFetchTransport).proxy = http.ProxyURL(mustParseURL(t, proxy.URL))
	_, err := client.Get("http://private.test/image")
	require.ErrorContains(t, err, "private IP")
	require.Empty(t, targets)
	resp, err := client.Get("http://cdn.test/image")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "8.8.8.8:80", <-targets)
	assert.Equal(t, "cdn.test", <-hosts)
}

// APIDUO:artifact-fetch:END

func createRewriteTestChannel(t *testing.T, settings string) int {
	t.Helper()
	channel := &model.Channel{Name: "rewrite-test", Key: "k", Status: 1, OtherSettings: settings}
	require.NoError(t, model.DB.Create(channel).Error)
	return channel.Id
}

func pointStorageAt(t *testing.T, server string, publicBase string) {
	t.Helper()
	withGlobalArtifactStorage(t, func(setting *system_setting.ArtifactStorageSetting) {
		setting.Enabled = true
		pathStyle := true
		setting.Targets = []system_setting.ArtifactStorageTarget{{
			Provider:      system_setting.ArtifactStorageProviderMinIO,
			Endpoint:      server,
			Bucket:        "artifacts",
			Region:        "us-east-1",
			AccessKey:     "key",
			SecretKey:     "secret",
			PathStyle:     &pathStyle,
			PublicBaseURL: publicBase,
		}}
	})
}

// pngBytes is large enough that its base64 form clears the "looks like an
// identifier" threshold; a real generated image is always well past it.
func pngBytes() []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x42}, 4096)...)
}

func TestResponseArtifactObjectKeyPartitionsByDate(t *testing.T) {
	now := time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC) // 北京时间 12 月 9 日零点
	artifactKeyNow = func() time.Time { return now }
	defer func() { artifactKeyNow = time.Now }()

	png := pngBytes()
	key, contentType := ResponseArtifactObjectKey(png, "", ArtifactKindAuto)
	require.Regexp(t, `^images/2026/12/09/[0-9a-f]{32}\.png$`, key)
	assert.Equal(t, "image/png", contentType)

	now = now.Add(24*time.Hour - time.Second)
	sameDay, _ := ResponseArtifactObjectKey(png, "", ArtifactKindAuto)
	assert.Equal(t, key, sameDay)

	now = now.Add(time.Second)
	nextDay, _ := ResponseArtifactObjectKey(png, "", ArtifactKindAuto)
	assert.Equal(t, "images/2026/12/10/"+strings.TrimPrefix(key, "images/2026/12/09/"), nextDay)

	other, _ := ResponseArtifactObjectKey(append(png, 1), "", ArtifactKindAuto)
	assert.Regexp(t, `^images/2026/12/10/[0-9a-f]{32}\.png$`, other)
	assert.NotEqual(t, nextDay, other)
}

func TestResponseArtifactObjectKeyPrefersBytesOverDeclaration(t *testing.T) {
	png := pngBytes()
	for _, declared := range []string{"image/jpeg", "application/octet-stream"} {
		key, contentType := ResponseArtifactObjectKey(png, declared, ArtifactKindAuto)
		assert.Equal(t, "image/png", contentType, declared)
		assert.Equal(t, ".png", filepath.Ext(key), declared)
	}

	data := []byte(`{"status":"ok"}`)
	key, contentType := ResponseArtifactObjectKey(data, "application/json", ArtifactKindAuto)
	assert.True(t, strings.HasPrefix(key, "response/"), key)
	assert.Equal(t, ".bin", filepath.Ext(key))
	assert.Equal(t, "application/json", contentType)
}

func TestResponseArtifactObjectKeyUnifiesSyncAndAsync(t *testing.T) {
	artifactKeyNow = func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }
	defer func() { artifactKeyNow = time.Now }()

	png := pngBytes()
	imageKey, imageType := ResponseArtifactObjectKey(png, "image/png", ArtifactKindImage)
	autoKey, autoType := ResponseArtifactObjectKey(png, "image/jpeg", ArtifactKindAuto)
	assert.Equal(t, imageKey, autoKey)
	assert.Equal(t, imageType, autoType)
}

func TestRewriteStoresRemoteImageAndRewritesURL(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)
	allowLoopbackFetches(t)

	imageBytes := pngBytes()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(cdn.Close)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	body := []byte(`{"created":1,"data":[{"url":"` + cdn.URL + `/image.png"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed, "a remote image must be replaced with its stored address")

	text := string(rewritten)
	assert.NotContains(t, text, cdn.URL, "the upstream link must not survive")
	assert.Contains(t, text, "https://cdn.example.com/images/")
	assert.Contains(t, text, ".png")
	assert.Equal(t, 1, storage.count())
	for _, stored := range storage.objects {
		assert.Equal(t, imageBytes, stored, "the stored bytes must match the source")
	}
}

// TestRewriteStoresB64JSON covers an explicit opt-in: the built-in rules skip
// b64_json, but a channel that selects it still gets the payload stored.
func TestRewriteStoresB64JSON(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	imageBytes := pngBytes()
	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t,
		`{"artifact_storage":{"enabled":true,"rewrite_paths":["$.data[*].b64_json"]}}`)
	encoded := base64.StdEncoding.EncodeToString(imageBytes)
	body := []byte(`{"data":[{"b64_json":"` + encoded + `"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	assert.NotContains(t, string(rewritten), encoded)
	assert.Contains(t, string(rewritten), "https://cdn.example.com/images/")
	assert.Equal(t, 1, storage.count())
}

func TestRewriteStoresDataURL(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"data":[{"url":"data:image/png;base64,` + encoded + `"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	assert.Contains(t, string(rewritten), "https://cdn.example.com/images/")
	assert.Equal(t, 1, storage.count())
}

// TestRewriteRefusesPrivateAddresses pins the SSRF guard: an upstream that points
// at the gateway's own network must not make it fetch anything.
func TestRewriteRefusesPrivateAddresses(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	imageBytes := pngBytes()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(cdn.Close)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	body := []byte(`{"data":[{"url":"` + cdn.URL + `/image.png"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	assert.False(t, changed, "a loopback address must not be fetched")
	assert.JSONEq(t, string(body), string(rewritten))
	assert.Equal(t, 0, storage.count())
}

func TestRewriteLeavesUnconfiguredChannelAlone(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t, "")
	body := []byte(`{"data":[{"url":"https://upstream.example.com/a.png"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	assert.False(t, changed)
	assert.JSONEq(t, string(body), string(rewritten))
	assert.Equal(t, 0, storage.count())
}

func TestRewriteLeavesNonJSONAlone(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	body := []byte("not json at all")
	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	assert.False(t, changed)
	assert.Equal(t, body, rewritten)
}

func TestRewriteFallsBackToPresignWithoutPublicBase(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)
	allowLoopbackFetches(t)

	imageBytes := pngBytes()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(cdn.Close)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	// No public base: the only address available is a signed one.
	pointStorageAt(t, storageServer.URL, "")

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	body := []byte(`{"data":[{"url":"` + cdn.URL + `/image.png"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	assert.Contains(t, string(rewritten), "X-Amz-Signature", "expected a presigned URL")
	assert.Equal(t, 1, storage.count())
}

func TestParseArtifactPath(t *testing.T) {
	cases := []struct {
		raw      string
		expected []pathSegment
	}{
		{"$.data[*].url", []pathSegment{
			{kind: segmentKey, key: "data"},
			{kind: segmentWildcard},
			{kind: segmentKey, key: "url"},
		}},
		{"$.data.0.url", []pathSegment{
			{kind: segmentKey, key: "data"},
			{kind: segmentIndex, index: 0},
			{kind: segmentKey, key: "url"},
		}},
		{"$.candidates[1].content.parts[0].inlineData.data", []pathSegment{
			{kind: segmentKey, key: "candidates"},
			{kind: segmentIndex, index: 1},
			{kind: segmentKey, key: "content"},
			{kind: segmentKey, key: "parts"},
			{kind: segmentIndex, index: 0},
			{kind: segmentKey, key: "inlineData"},
			{kind: segmentKey, key: "data"},
		}},
		{"$.content[*].source.data", []pathSegment{
			{kind: segmentKey, key: "content"},
			{kind: segmentWildcard},
			{kind: segmentKey, key: "source"},
			{kind: segmentKey, key: "data"},
		}},
	}
	for _, testCase := range cases {
		segments, err := parseArtifactPath(testCase.raw)
		require.NoError(t, err, testCase.raw)
		assert.Equal(t, testCase.expected, segments, testCase.raw)
	}
}

func TestParseArtifactPathRejectsInvalid(t *testing.T) {
	for _, raw := range []string{"", "   ", "$", "$.", "$.a..b"} {
		_, err := parseArtifactPath(raw)
		assert.Error(t, err, "selector %q must be rejected", raw)
	}
}

// TestRewriteUsesCustomSelector proves the selector mode replaces the built-in
// matching rather than adding to it: a plain "url" outside the selector must be
// left alone.
func TestRewriteUsesCustomSelector(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t,
		`{"artifact_storage":{"enabled":true,"rewrite_paths":["$.result.media.data"]}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"result":{"media":{"data":"` + encoded + `"}},"url":"https://untouched.example.com/x.png"}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	text := string(rewritten)
	assert.NotContains(t, text, encoded, "the selected field must be replaced")
	assert.Contains(t, text, "https://cdn.example.com/images/")
	assert.Contains(t, text, "https://untouched.example.com/x.png",
		"a field outside the selectors must stay untouched")
	assert.Equal(t, 1, storage.count())
}

// TestRewriteSelectorWildcardAndIndex covers the two addressing forms on a
// realistic Gemini-shaped body.
func TestRewriteSelectorWildcardAndIndex(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t,
		`{"artifact_storage":{"enabled":true,"rewrite_paths":["$.candidates[*].content.parts[*].inlineData.data"]}}`)
	first := base64.StdEncoding.EncodeToString(pngBytes())
	second := base64.StdEncoding.EncodeToString(append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x7f}, 4096)...))
	body := []byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` +
		first + `"}},{"inlineData":{"mimeType":"image/png","data":"` + second + `"}}]}}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	text := string(rewritten)
	assert.NotContains(t, text, first)
	assert.NotContains(t, text, second)
	assert.Equal(t, 2, storage.count(), "both parts must be stored")
}

// TestGlobalRewritePathsApplyToChannel covers the inheritance rule: a channel
// without its own selectors uses the gateway-wide default.
func TestGlobalRewritePathsApplyToChannel(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")
	withGlobalArtifactStorage(t, func(setting *system_setting.ArtifactStorageSetting) {
		setting.RewritePaths = []string{"$.result.media.data"}
	})

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"result":{"media":{"data":"` + encoded + `"}}}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	assert.NotContains(t, string(rewritten), encoded)
	assert.Equal(t, 1, storage.count())
}

// TestChannelRewritePathsReplaceGlobal makes sure a channel list is not merged
// with the default: a rule the channel did not declare must not fire.
func TestChannelRewritePathsReplaceGlobal(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")
	withGlobalArtifactStorage(t, func(setting *system_setting.ArtifactStorageSetting) {
		setting.RewritePaths = []string{"$.globalOnly.data"}
	})

	channelID := createRewriteTestChannel(t,
		`{"artifact_storage":{"enabled":true,"rewrite_paths":["$.channelOnly.data"]}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"globalOnly":{"data":"` + encoded + `"},"channelOnly":{"data":"` + encoded + `"}}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	text := string(rewritten)
	assert.Equal(t, 1, storage.count(), "only the channel rule may fire")
	// The global-only field must keep its payload because that rule was replaced.
	assert.Contains(t, text, `"globalOnly":{"data":"`+encoded[:32])
}

// TestSelectorArrowWritesToSiblingField covers the form that makes a payload
// field safe to handle: the address goes to "url", the payload is cleared.
func TestSelectorArrowWritesToSiblingField(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t,
		`{"artifact_storage":{"enabled":true,"rewrite_paths":["$.data[*].b64_json => url clear"]}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"data":[{"b64_json":"` + encoded + `"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	require.True(t, changed)
	text := string(rewritten)
	assert.NotContains(t, text, encoded, "the payload must be cleared")
	assert.Contains(t, text, `"url":"https://cdn.example.com/images/`)
	assert.Equal(t, 1, storage.count())
}

// TestB64JsonIgnoredByDefault pins the decision to leave b64_json alone unless a
// channel opts in: overwriting it with a URL breaks decoding clients.
func TestB64JsonIgnoredByDefault(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	storage := &rewriteFakeS3{objects: map[string][]byte{}}
	storageServer := httptest.NewServer(storage)
	t.Cleanup(storageServer.Close)
	pointStorageAt(t, storageServer.URL, "https://cdn.example.com")

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	encoded := base64.StdEncoding.EncodeToString(pngBytes())
	body := []byte(`{"data":[{"b64_json":"` + encoded + `"}]}`)

	rewritten, changed := RewriteResponseArtifacts(context.Background(), channelID, body)
	assert.False(t, changed, "b64_json must not be rewritten by the built-in rules")
	assert.JSONEq(t, string(body), string(rewritten))
	assert.Equal(t, 0, storage.count())
}

// TestRewriteInPlaceSkipsEventStream makes sure SSE bodies are never buffered.
func TestRewriteInPlaceSkipsEventStream(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	channelID := createRewriteTestChannel(t, `{"artifact_storage":{"enabled":true}}`)
	payload := "data: {\"url\":\"https://upstream.example.com/a.png\"}\n\n"
	response := &http.Response{
		Header:        http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:          io.NopCloser(strings.NewReader(payload)),
		ContentLength: int64(len(payload)),
	}

	result := RewriteResponseArtifactsInPlace(context.Background(), channelID, response)
	body, err := io.ReadAll(result.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, string(body))
}

// TestRewriteInPlaceKeepsBodyReadableOnNoChange covers the replay path: a body
// that is read for inspection must still be delivered intact.
func TestRewriteInPlaceKeepsBodyReadableOnNoChange(t *testing.T) {
	setupRewriteTestDB(t)
	resetArtifactTargetHealth(t)

	channelID := createRewriteTestChannel(t, "")
	payload := `{"data":[{"url":"https://upstream.example.com/a.png"}]}`
	response := &http.Response{
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(payload)),
		ContentLength: int64(len(payload)),
	}

	result := RewriteResponseArtifactsInPlace(context.Background(), channelID, response)
	body, err := io.ReadAll(result.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, string(body))
}

// 上游把自己的字节一律标成 octet-stream（COS 直链常见）时，照抄会让图片在
// 严格客户端里变成"下载一个文件"，而对象 key 早就按魔数补了 .png —— 两边打架。
func TestContentTypeForSniffsGenericBinary(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n" + "0123456789abcdef")
	cases := []struct {
		header string
		want   string
	}{
		{"application/octet-stream", "image/png"},
		{"binary/octet-stream; charset=binary", "image/png"},
		{"", "image/png"},
		// 上游明确声明了具体类型就以它为准，不越权重判。
		{"image/jpeg", "image/jpeg"},
		{"text/plain; charset=utf-8", "text/plain; charset=utf-8"},
	}
	for _, c := range cases {
		if got := contentTypeFor(c.header, png); got != c.want {
			t.Errorf("contentTypeFor(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

// 把「客户端要 b64、上游只给链接」这条真实路径跑一遍：下载 → 类型按魔数重判。
//
// 校验器和 client 都是包级变量，替换掉就能让 httptest 的 127.0.0.1 通过
// —— 生产里它们拦的正是这种地址，这里换掉的只是测试夹具，不是被测逻辑。
func TestFetchArtifactBytesDownloadsAndSniffsType(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n" + "0123456789abcdef")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 故意用通用二进制类型：COS 直链就是这样，必须靠魔数纠正。
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	previousValidator, previousClient := artifactFetchURLValidator, artifactFetchClient
	artifactFetchURLValidator = func(_ context.Context, raw string) (*url.URL, error) { return url.Parse(raw) }
	artifactFetchClient = &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(func() {
		artifactFetchURLValidator, artifactFetchClient = previousValidator, previousClient
	})

	got, contentType, err := FetchArtifactBytes(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if !bytes.Equal(got, png) {
		t.Errorf("bytes mismatch: got %d, want %d", len(got), len(png))
	}
	if contentType != "image/png" {
		t.Errorf("contentType = %q, want image/png", contentType)
	}
}

// 同一请求复用已下载字节，但不能跨请求泄漏或在取消后继续交付缓存。
func TestArtifactFetchScopeReusesOnlyCurrentRequest(t *testing.T) {
	allowLoopbackFetches(t)
	previousClient := artifactFetchClient
	artifactFetchClient = &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(func() { artifactFetchClient = previousClient })
	var calls atomic.Int32
	payload := []byte("\x89PNG\r\n\x1a\nfixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)

	ctx := WithArtifactFetchScope(context.Background())
	first, mime, err := FetchArtifactBytesWith(ctx, server.URL+"/a.png", func(fetchCtx context.Context, raw string) ([]byte, error) {
		request, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		response, err := server.Client().Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		return io.ReadAll(response.Body)
	})
	require.NoError(t, err)
	assert.Equal(t, "image/png", mime)
	assert.Equal(t, payload, first)
	_, _, err = FetchArtifactBytes(ctx, server.URL+"/a.png")
	require.NoError(t, err)
	assert.EqualValues(t, 1, calls.Load(), "the final storage path must reuse the step download")

	_, _, err = FetchArtifactBytes(WithArtifactFetchScope(context.Background()), server.URL+"/a.png")
	require.NoError(t, err)
	assert.EqualValues(t, 2, calls.Load(), "a new request must fetch independently")
	ClearArtifactFetchScope(ctx)
	_, _, err = FetchArtifactBytes(ctx, server.URL+"/a.png")
	require.NoError(t, err)
	assert.EqualValues(t, 3, calls.Load(), "a released intermediate product must not remain cached")

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err = FetchArtifactBytes(canceled, server.URL+"/a.png")
	require.ErrorIs(t, err, context.Canceled)

	originalValidator := artifactFetchURLValidator
	artifactFetchURLValidator = func(context.Context, string) (*url.URL, error) { return nil, errors.New("source blocked") }
	t.Cleanup(func() { artifactFetchURLValidator = originalValidator })
	_, _, err = FetchArtifactBytes(ctx, server.URL+"/a.png")
	require.ErrorContains(t, err, "blocked", "a cache hit must still pass URL validation")
}

// 上游返回非 2xx 时必须报错，让调用方保留原引用而不是写入一段错误页。
func TestFetchArtifactBytesRejectsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	previousValidator, previousClient := artifactFetchURLValidator, artifactFetchClient
	artifactFetchURLValidator = func(_ context.Context, raw string) (*url.URL, error) { return url.Parse(raw) }
	artifactFetchClient = &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(func() {
		artifactFetchURLValidator, artifactFetchClient = previousValidator, previousClient
	})

	if _, _, err := FetchArtifactBytes(context.Background(), srv.URL); err == nil {
		t.Fatal("a 404 must not be treated as a downloadable artifact")
	}
}

// 没有渠道存储时一律回答「不必下载」：没有地方落盘，下载只是白跑一趟。
// 这也是图片协议渠道在没有配存储时的行为基线。
func TestArtifactStorageCoversEmptyChain(t *testing.T) {
	if !ArtifactStorageCovers(0, "https://upstream.example.com/files/a.jpg") {
		t.Error("an empty chain must answer true")
	}
	if !ArtifactStorageCovers(0, "") {
		t.Error("an empty reference must answer true")
	}
}
