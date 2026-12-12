package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtifactStorageBackendCachePrefixAndTTL(t *testing.T) {
	fake := &rewriteFakeS3{objects: map[string][]byte{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	const base = "https://cdn.test/artifacts"
	pointStorageAt(t, server.URL, base)
	channel := &model.Channel{OtherSettings: `{"artifact_storage":{"enabled":true}}`}
	global := system_setting.GetArtifactStorageSetting()
	global.PresignTTLSeconds = 60
	resolve := func() *ResolvedArtifactStorage {
		t.Helper()
		chain := ResolveArtifactStorageChain(channel)
		require.NotNil(t, chain)
		require.Len(t, chain.Targets, 1)
		return chain.Targets[0]
	}

	const key = "images/same.png"
	var first *ResolvedArtifactStorage
	for _, prefix := range []string{"first", "second"} {
		global.Targets[0].Prefix = "/" + prefix + "/"
		target := resolve()
		stored, err := persistToTargets(t.Context(), []*ResolvedArtifactStorage{target}, key, "image/png", []byte(prefix))
		require.NoError(t, err)
		assert.Equal(t, base+"/"+prefix+"/"+key, stored.URL)
		if first == nil {
			first = target
		} else {
			assert.NotSame(t, first.Backend, target.Backend)
			assert.Equal(t, first.healthKey, target.healthKey)
		}
	}
	fake.mu.Lock()
	assert.Equal(t, map[string][]byte{"first/" + key: []byte("first"), "second/" + key: []byte("second")}, fake.objects)
	fake.mu.Unlock()

	global.Targets[0].Prefix = "first"
	global.Targets[0].PublicBaseURL = ""
	assert.Same(t, first.Backend, resolve().Backend)
	global.PresignTTLSeconds = 120
	updated := resolve()
	signed, err := updated.artifactURL(t.Context(), key)
	require.NoError(t, err)
	u, err := url.Parse(signed)
	require.NoError(t, err)
	assert.Equal(t, "/artifacts/first/"+key, u.Path)
	assert.Equal(t, "120", u.Query().Get("X-Amz-Expires"))
	assert.Equal(t, first.healthKey, updated.healthKey)
}

// 公开存储池是给「没有服务渠道」的网关产物用的（MCP 音频）。两条判据：
// 没有 PublicBaseURL 的目标必须跳过，写成功后必须返回公开前缀下的永久地址。

func TestPublicArtifactTargetsSkipPresignOnly(t *testing.T) {
	withGlobalArtifactStorage(t, func(setting *system_setting.ArtifactStorageSetting) {
		setting.Enabled = true
		pathStyle := true
		setting.Targets = []system_setting.ArtifactStorageTarget{{
			Provider:  system_setting.ArtifactStorageProviderMinIO,
			Endpoint:  "http://127.0.0.1:9000",
			Bucket:    "artifacts",
			AccessKey: "key",
			SecretKey: "secret",
			PathStyle: &pathStyle,
		}}
	})
	resetArtifactTargetHealth(t)

	if got := ResolvePublicGlobalArtifactTargets(); len(got) != 0 {
		t.Fatalf("没有 PublicBaseURL 的目标应被跳过，实际 %d 个", len(got))
	}
	_, err := PersistPublicArtifact(context.Background(), "mcp/audio/a.mp3", "audio/mpeg", []byte("ID3"))
	if !errors.Is(err, ErrPublicArtifactStorageUnavailable) {
		t.Fatalf("应回 ErrPublicArtifactStorageUnavailable，实际 %v", err)
	}
}

func TestPersistPublicArtifactUsesPublicURL(t *testing.T) {
	fake := &rewriteFakeS3{objects: map[string][]byte{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	pointStorageAt(t, server.URL, "https://cdn.test/artifacts")
	resetArtifactTargetHealth(t)

	key := "mcp/audio/2026/12/01/a.mp3"
	url, err := PersistPublicArtifact(context.Background(), key, "audio/mpeg", []byte("ID3"))
	require.NoError(t, err)
	assert.Equal(t, "https://cdn.test/artifacts/"+key, url)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, []byte("ID3"), fake.objects[key])
}
