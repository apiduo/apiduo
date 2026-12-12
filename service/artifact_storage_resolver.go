package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/blobstore"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// ResolvedArtifactStorage is one usable destination in the fallback chain.
type ResolvedArtifactStorage struct {
	Backend blobstore.Backend
	// Source is "channel" or "global". It is reported in logs, never used for
	// control flow.
	Source string
	// TargetKey identifies the destination across a stored reference.
	TargetKey string
	// PublicBaseURL, when set, is the permanent address prefix the bucket is
	// reachable at. Without it a stored object only has a presigned URL, which
	// expires and would break the response it was written into.
	PublicBaseURL string
	// MaxObjectBytes caps one stored object. Zero means "use the gateway
	// constant".
	MaxObjectBytes int64
	// keyPrefix is the bucket prefix from the target config. Backend calls apply
	// it themselves; a public URL is built here and has to include it too.
	keyPrefix string
	// healthKey identifies this target's failure record.
	healthKey blobBackendKey
}

// ArtifactStorageChain is the ordered list of destinations a write tries, plus
// the rules that decide which response fields are worth storing.
type ArtifactStorageChain struct {
	Targets []*ResolvedArtifactStorage
	// RewritePaths is the channel's selector list, falling back to the
	// gateway-wide default. Empty means the built-in field matching applies.
	RewritePaths []string
	// FieldNames is the key set used when RewritePaths is empty.
	FieldNames map[string]struct{}
}

// Empty reports whether nothing is configured for this channel.
func (c *ArtifactStorageChain) Empty() bool {
	return c == nil || len(c.Targets) == 0
}

// ArtifactStorageCovers reports whether a URL needs no further storage work.
//
// Two cases answer yes. It already lives in this channel's bucket (prefix match
// on PublicBaseURL), or the channel has no storage at all — the second is not a
// property of the URL but of the caller's world, and it is the honest answer:
// there is nowhere to put the bytes, so downloading them would only waste a
// round trip.
//
// This is what lets an image-protocol channel keep its promise. artifact
// storage being enabled means "this channel's products stay in our bucket";
// a provider that answers with a link instead of base64 is a different shape of
// the same product, not an exemption. A target without PublicBaseURL can only
// produce presigned addresses, so its objects cannot be recognised by prefix;
// they are fetched once and re-stored under the same content-addressed key,
// which is idempotent but does cost one download.
func ArtifactStorageCovers(channelID int, rawURL string) bool {
	chain := ResolveArtifactStorageChainForChannelID(channelID)
	if chain.Empty() {
		return true
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return true
	}
	for _, target := range chain.Targets {
		if target.PublicBaseURL != "" && strings.HasPrefix(trimmed, target.PublicBaseURL) {
			return true
		}
	}
	return false
}

// StoredArtifact is the result of a successful write.
type StoredArtifact struct {
	// Key is the object key inside the bucket.
	Key string
	// URL is the address to write back into the response. It is a permanent
	// link when the target declares PublicBaseURL, otherwise a presigned URL.
	URL string
	// APIDUO:task-image-artifact:BEGIN
	Expiring bool
	// APIDUO:task-image-artifact:END
	// Size is the number of stored bytes.
	Size int64
	// Backend identifies which target accepted the write.
	Backend string
}

const (
	ArtifactStorageSourceChannel = "channel"
	ArtifactStorageSourceGlobal  = "global"

	// maxCachedBlobBackends bounds the client cache. Each entry holds an HTTP
	// connection pool, so the number is small on purpose.
	maxCachedBlobBackends = 64
)

// blobBackendKey identifies a connection and its shared failure record.
//
// The secret is hashed rather than stored: correcting a wrong secret must start
// a clean slate, but the plaintext does not belong in a key that may end up in
// a log line.
type blobBackendKey struct {
	endpoint      string
	bucket        string
	region        string
	accessKey     string
	secretKeyHash string
	pathStyle     bool
}

type blobBackendCacheKey struct {
	connection blobBackendKey
	prefix     string
	presignTTL time.Duration
}

var (
	blobBackendMu    sync.Mutex
	blobBackendCache = make(map[blobBackendCacheKey]blobstore.Backend, 4)
)

// ResolveArtifactStorageChainForChannelID is the entry point for a request that
// only carries the channel id.
func ResolveArtifactStorageChainForChannelID(channelID int) *ArtifactStorageChain {
	if channelID <= 0 {
		return nil
	}
	channel, err := model.CacheGetChannel(channelID)
	if err != nil || channel == nil {
		return nil
	}
	return ResolveArtifactStorageChain(channel)
}

// ResolveArtifactStorageChain builds the fallback chain for one channel.
//
// A channel that never opted in returns nil even when the gateway-wide pool is
// configured: leaving the box clear means "leave the response untouched", not
// "use the default". Opting in without an endpoint is the inherit case and
// yields the global pool alone.
func ResolveArtifactStorageChain(channel *model.Channel) *ArtifactStorageChain {
	channelConfig := channelArtifactStorage(channel)
	if !channelConfig.IsEnabled() {
		return nil
	}

	global := system_setting.GetArtifactStorageSetting()
	maxObjectBytes := global.MaxObjectBytes

	targets := make([]*ResolvedArtifactStorage, 0, len(global.Targets)+1)
	seen := make(map[string]struct{}, len(global.Targets)+1)

	if channelConfig.HasOverride() {
		if resolved := resolveChannelTarget(channelConfig, global, maxObjectBytes); resolved != nil {
			seen[resolved.TargetKey] = struct{}{}
			targets = append(targets, resolved)
		}
	}

	for _, target := range global.EffectiveTargets() {
		config, ok := target.BlobConfig(global.PresignTTLSeconds)
		if !ok {
			continue
		}
		key := storageTargetKey(config)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if resolved := newResolvedArtifactStorage(config, target.PublicBaseURL, ArtifactStorageSourceGlobal, maxObjectBytes); resolved != nil {
			targets = append(targets, resolved)
		}
	}

	if len(targets) == 0 {
		return nil
	}
	// A channel's own selectors replace the default rather than extend it: a
	// provider-specific rule set is meant to be the whole truth for that channel.
	paths := channelConfig.RewritePaths
	if len(paths) == 0 {
		paths = global.RewritePaths
	}
	return &ArtifactStorageChain{
		Targets:      targets,
		RewritePaths: paths,
		FieldNames:   global.EffectiveFieldNames(),
	}
}

// resolveChannelTarget turns the channel override into a target, inheriting
// every field it leaves blank from the first global entry.
func resolveChannelTarget(
	channelConfig *dto.ChannelArtifactStorageConfig,
	global *system_setting.ArtifactStorageSetting,
	maxObjectBytes int64,
) *ResolvedArtifactStorage {
	inherited := system_setting.ArtifactStorageTarget{}
	if candidates := global.EffectiveTargets(); len(candidates) > 0 {
		inherited = candidates[0]
	}

	target := system_setting.ArtifactStorageTarget{
		Provider:  channelConfig.Provider,
		Endpoint:  strings.TrimSpace(channelConfig.Endpoint),
		Bucket:    firstNonEmpty(channelConfig.Bucket, inherited.Bucket),
		Region:    firstNonEmpty(channelConfig.Region, inherited.Region),
		AccessKey: firstNonEmpty(channelConfig.AccessKey, inherited.AccessKey),
		SecretKey: firstNonEmpty(channelConfig.SecretKey, inherited.SecretKey),
		Prefix:    firstNonEmpty(channelConfig.Prefix, inherited.Prefix),
	}
	// Addressing style: an explicit choice wins, then the provider's own
	// default, and only an unspecified provider falls back to the global target.
	switch {
	case channelConfig.PathStyle != nil:
		target.PathStyle = channelConfig.PathStyle
	case channelConfig.Provider != "":
		target.PathStyle = nil
	default:
		target.PathStyle = inherited.PathStyle
	}

	config, ok := target.BlobConfig(global.PresignTTLSeconds)
	if !ok {
		return nil
	}
	return newResolvedArtifactStorage(
		config,
		firstNonEmpty(channelConfig.PublicBaseURL, inherited.PublicBaseURL),
		ArtifactStorageSourceChannel,
		maxObjectBytes,
	)
}

func channelArtifactStorage(channel *model.Channel) *dto.ChannelArtifactStorageConfig {
	if channel == nil {
		return nil
	}
	return channel.GetOtherSettings().ArtifactStorage
}

// All targets arrive with the prefix and default TTL normalized by BlobConfig.
func newResolvedArtifactStorage(config blobstore.Config, publicBaseURL, source string, maxObjectBytes int64) *ResolvedArtifactStorage {
	backend, err := cachedBlobBackend(config)
	if err != nil || backend == nil {
		return nil
	}
	return &ResolvedArtifactStorage{
		Backend:        backend,
		Source:         source,
		TargetKey:      storageTargetKey(config),
		PublicBaseURL:  strings.TrimSuffix(strings.TrimSpace(publicBaseURL), "/"),
		MaxObjectBytes: maxObjectBytes,
		keyPrefix:      strings.Trim(config.Prefix, "/"),
		healthKey:      blobBackendKeyOf(config),
	}
}

// storageTargetKey is the stable identity of a destination.
func storageTargetKey(config blobstore.Config) string {
	return config.Endpoint + "|" + config.Bucket
}

func cachedBlobBackend(config blobstore.Config) (blobstore.Backend, error) {
	key := blobBackendCacheKey{
		connection: blobBackendKeyOf(config),
		prefix:     config.Prefix,
		presignTTL: config.PresignTTL,
	}

	blobBackendMu.Lock()
	defer blobBackendMu.Unlock()
	if backend, ok := blobBackendCache[key]; ok {
		return backend, nil
	}
	if len(blobBackendCache) >= maxCachedBlobBackends {
		clear(blobBackendCache)
	}
	backend, err := blobstore.NewS3(config)
	if err != nil {
		return nil, err
	}
	blobBackendCache[key] = backend
	return backend, nil
}

func blobBackendKeyOf(config blobstore.Config) blobBackendKey {
	digest := sha256.Sum256([]byte(config.SecretKey))
	return blobBackendKey{
		endpoint:      config.Endpoint,
		bucket:        config.Bucket,
		region:        config.Region,
		accessKey:     config.AccessKey,
		secretKeyHash: hex.EncodeToString(digest[:8]),
		pathStyle:     config.PathStyle,
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// PersistArtifactBytes writes one object and returns the address to hand back
// to the client.
//
// The chain is walked in order and the first success wins; a target that just
// failed is skipped until its cooldown expires, so one dead bucket cannot slow
// every response down. When every target fails the caller keeps the original
// upstream link, which is why this returns an error instead of falling back
// inside.
func PersistArtifactBytes(ctx context.Context, channelID int, objectKey, contentType string, data []byte) (*StoredArtifact, error) {
	if len(data) == 0 {
		return nil, ErrTaskArtifactStoreDisabled
	}
	chain := ResolveArtifactStorageChainForChannelID(channelID)
	if chain.Empty() {
		return nil, ErrTaskArtifactStoreDisabled
	}
	if err := blobstore.ValidateKey(objectKey); err != nil {
		return nil, err
	}
	return persistToTargets(ctx, chain.Targets, objectKey, contentType, data)
}

// ErrPublicArtifactStorageUnavailable 表示没有任何配置了公开访问前缀的目标。
var ErrPublicArtifactStorageUnavailable = errors.New("no artifact storage target with a public base URL is configured")

// ResolvePublicGlobalArtifactTargets 返回网关级、带公开前缀的存储目标。
//
// 与渠道链的区别是「没有渠道」：MCP 生成的音频是网关自己的产物，不是某个
// 渠道的商品，而 ResolveArtifactStorageChainForChannelID 对 channelID <= 0
// 直接返回 nil。这里只取全局池，并跳过没有 PublicBaseURL 的目标 —— 没有公开
// 前缀只能出 15 分钟预签名链接，放进聊天记录等于死链。
func ResolvePublicGlobalArtifactTargets() []*ResolvedArtifactStorage {
	global := system_setting.GetArtifactStorageSetting()
	targets := make([]*ResolvedArtifactStorage, 0, len(global.Targets))
	seen := make(map[string]struct{}, len(global.Targets))
	for _, target := range global.EffectiveTargets() {
		if strings.TrimSpace(target.PublicBaseURL) == "" {
			continue
		}
		config, ok := target.BlobConfig(global.PresignTTLSeconds)
		if !ok {
			continue
		}
		key := storageTargetKey(config)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if resolved := newResolvedArtifactStorage(config, target.PublicBaseURL, ArtifactStorageSourceGlobal, global.MaxObjectBytes); resolved != nil {
			targets = append(targets, resolved)
		}
	}
	return targets
}

// PublicArtifactStorageStatus 返回公开存储的配置状态与当下可用性。
//
// 两个状态必须分开：没配置是运维要改配置，全部冷却只是等一会儿。预检用它，
// 避免「所有目标都在冷却，仍然发起合成，然后再计费失败」。
func PublicArtifactStorageStatus() (configured, ready bool) {
	targets := ResolvePublicGlobalArtifactTargets()
	if len(targets) == 0 {
		return false, false
	}
	for _, target := range targets {
		if !artifactTargetCoolingDown(target.healthKey) {
			return true, true
		}
	}
	return true, false
}

// PersistPublicArtifact 把字节写入公开存储池并返回永久地址。
//
// 没有公开目标时返回 ErrPublicArtifactStorageUnavailable，而不是退回预签名：
// 调用方（MCP 音频）需要一个能长期打开的链接。
func PersistPublicArtifact(ctx context.Context, objectKey, contentType string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("artifact is empty")
	}
	if err := blobstore.ValidateKey(objectKey); err != nil {
		return "", err
	}
	targets := ResolvePublicGlobalArtifactTargets()
	if len(targets) == 0 {
		return "", ErrPublicArtifactStorageUnavailable
	}
	stored, err := persistToTargets(ctx, targets, objectKey, contentType, data)
	if err != nil {
		return "", err
	}
	return stored.URL, nil
}

// persistToTargets 按顺序写目标，第一个成功即返回。
func persistToTargets(ctx context.Context, targets []*ResolvedArtifactStorage, objectKey, contentType string, data []byte) (*StoredArtifact, error) {
	options := blobstore.PutOptions{
		ContentType:   strings.TrimSpace(contentType),
		ContentLength: int64(len(data)),
	}

	var lastErr error
	for _, target := range targets {
		// APIDUO:task-image-artifact:BEGIN
		if target.MaxObjectBytes > 0 && options.ContentLength > target.MaxObjectBytes {
			lastErr = errors.New("artifact exceeds the configured maximum object size")
			continue
		}
		// APIDUO:task-image-artifact:END
		if artifactTargetCoolingDown(target.healthKey) {
			continue
		}
		object, putErr := target.Backend.Put(ctx, objectKey, bytes.NewReader(data), options)
		if putErr != nil {
			/* APIDUO:task-image-artifact:BEGIN */
			// 调用方自己的超时/取消不是目标故障。把共享目标打进冷却，会让
			// 同期所有请求一起跳过这个健康的桶 —— 任务转存用了较短的交付
			// 预算，这种误伤必须有边界。
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			/* APIDUO:task-image-artifact:END */
			lastErr = putErr
			logArtifactTargetFailure(target.healthKey, putErr)
			continue
		}
		clearArtifactTargetFailure(target.healthKey)
		url, urlErr := target.artifactURL(ctx, objectKey)
		if urlErr != nil {
			return nil, urlErr
		}
		return &StoredArtifact{
			Key:     objectKey,
			URL:     url,
			Size:    object.Size,
			Backend: target.TargetKey,
			// APIDUO:task-image-artifact:BEGIN
			Expiring: target.PublicBaseURL == "",
			// APIDUO:task-image-artifact:END
		}, nil
	}

	if lastErr == nil {
		lastErr = ErrTaskArtifactStoreDisabled
	}
	return nil, lastErr
}

// artifactURL is the address written back into the response.
//
// A public base yields a permanent link, which is what makes a rewritten body
// stay valid. Without one the only honest address is a presigned URL: it expires,
// so the caller must be aware the link has a deadline.
func (t *ResolvedArtifactStorage) artifactURL(ctx context.Context, objectKey string) (string, error) {
	if t.PublicBaseURL != "" {
		key := strings.TrimLeft(objectKey, "/")
		if t.keyPrefix != "" {
			key = t.keyPrefix + "/" + key
		}
		return t.PublicBaseURL + "/" + key, nil
	}
	return t.Backend.PresignGet(ctx, objectKey, 0)
}
