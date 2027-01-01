package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Negative cache for non-existent API token keys (P0-b).
//
// Problem closed: ValidateUserToken -> GetTokenByKey -> readLiveToken queried
// MySQL on every cache miss. Random "sk-..." scans (millions of unique guesses)
// never hit Redis and hammered the primary database with misses.
//
// Scope: ONLY gorm.ErrRecordNotFound from the initial key lookup is cached here
// (never disabled/exhausted/expired tokens, so topping up or enabling a token is
// not delayed). TTL is short (default 30s) and explicitly invalidated by GORM
// write hooks on Token creation/save/update/restore, so a newly created token
// whose key was previously probed as negative becomes usable immediately.

const tokenNegativeCacheTTLSeconds = 30

type tokenNegEntry struct {
	expiresAt time.Time
}

var (
	tokenNegMu    sync.RWMutex
	tokenNegLocal = make(map[string]tokenNegEntry, 1024)
	tokenNegSeq   uint64
	tokenNegHooks sync.Map // map[*gorm.DB]struct{} to avoid registering GORM callbacks twice
)

func tokenNegativeCacheEnabled() bool {
	return common.GetEnvOrDefaultBool("APIDUO_TOKEN_NEGATIVE_CACHE_ENABLED", true)
}

func tokenNegKey(key string) string {
	sum := sha256.Sum256([]byte("neg:" + key))
	return "token:neg:" + hex.EncodeToString(sum[:16])
}

func localNegLookup(hkey string, now time.Time) bool {
	tokenNegMu.RLock()
	e, ok := tokenNegLocal[hkey]
	tokenNegMu.RUnlock()
	if !ok {
		return false
	}
	if now.After(e.expiresAt) {
		tokenNegMu.Lock()
		if cur, exists := tokenNegLocal[hkey]; exists && now.After(cur.expiresAt) {
			delete(tokenNegLocal, hkey)
		}
		tokenNegMu.Unlock()
		return false
	}
	return true
}

func localNegStore(hkey string, ttl time.Duration) {
	now := time.Now()
	tokenNegMu.Lock()
	// Bound memory: opportunistically drop expired entries when map grows large.
	if len(tokenNegLocal) >= 50000 {
		for k, v := range tokenNegLocal {
			if now.After(v.expiresAt) {
				delete(tokenNegLocal, k)
			}
		}
		if len(tokenNegLocal) >= 80000 {
			// Hard cap reached: clear oldest-half via full reset of ephemeral negative hints.
			tokenNegLocal = make(map[string]tokenNegEntry, 1024)
		}
	}
	tokenNegLocal[hkey] = tokenNegEntry{expiresAt: now.Add(ttl)}
	tokenNegMu.Unlock()
}

func localNegDelete(hkey string) {
	tokenNegMu.Lock()
	delete(tokenNegLocal, hkey)
	tokenNegMu.Unlock()
}

func negCacheGet(ctx context.Context, key string) bool {
	hkey := tokenNegKey(key)
	if localNegLookup(hkey, time.Now()) {
		return true
	}
	if common.RedisEnabled && common.RDB != nil {
		if common.RDB.Exists(ctx, hkey).Val() > 0 {
			localNegStore(hkey, 5*time.Second)
			return true
		}
	}
	return false
}

func negCacheAdd(key string) {
	if key == "" {
		return
	}
	ttl := time.Duration(tokenNegativeCacheTTLSeconds) * time.Second
	hkey := tokenNegKey(key)
	localNegStore(hkey, ttl)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_ = common.RDB.Set(ctx, hkey, "1", ttl).Err()
	}
}

// negCacheClearKey removes any negative marker for a concrete token key. Called
// on token creation/mutation so freshly provisioned keys never wait for TTL.
func negCacheClearKey(key string) {
	if key == "" {
		return
	}
	hkey := tokenNegKey(key)
	localNegDelete(hkey)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_ = common.RDB.Del(ctx, hkey).Err()
	}
}

// registerTokenNegativeCacheHooks attaches idempotent GORM callbacks on a *gorm.DB
// handle so any created/updated/restored token row clears its negative cache entry.
func registerTokenNegativeCacheHooks(db *gorm.DB) {
	if db == nil {
		return
	}
	if _, loaded := tokenNegHooks.LoadOrStore(db, struct{}{}); loaded {
		return
	}
	clearForDest := func(db *gorm.DB) {
		switch v := db.Statement.Dest.(type) {
		case *Token:
			negCacheClearKey(v.Key)
		case []*Token:
			for _, t := range v {
				if t != nil {
					negCacheClearKey(t.Key)
				}
			}
		}
	}
	_ = db.Callback().Create().After("gorm:create").Register("apiduo:token_neg_cache_clear_create", clearForDest)
	_ = db.Callback().Update().After("gorm:update").Register("apiduo:token_neg_cache_clear_update", clearForDest)
	_ = db.Callback().Delete().After("gorm:delete").Register("apiduo:token_neg_cache_clear_delete", clearForDest)
}

var errTokenNegativeCached = gorm.ErrRecordNotFound

// IsEnabledTokenCacheHit performs a strict positive-cache check (MAC + QuotaEpoch
// verified, status==enabled) without touching MySQL. Used by the ingress anti-
// stuffing guard to let legitimate cached keys through from an attacking/banned IP.
func IsEnabledTokenCacheHit(key string) bool {
	if !common.RedisEnabled || key == "" {
		return false
	}
	if negCacheGet(context.Background(), key) {
		return false
	}
	tok, err := cacheGetTokenByKey(key)
	return err == nil && tok != nil && tok.Status == common.TokenStatusEnabled
}

// IsTokenNegativeCached reports (via cache-only O(1) lookup, never DB) whether the
// given token key was recently confirmed non-existent. Used by the ingress guard
// to reject known-negative keys before they reach TokenAuth and its logging.
func IsTokenNegativeCached(key string) bool {
	if !tokenNegativeCacheEnabled() || key == "" || len(key) > 64 {
		return false
	}
	return negCacheGet(context.Background(), key)
}

func isRecordNotFoundErr(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}
