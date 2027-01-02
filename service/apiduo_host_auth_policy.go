package service

import (
	"errors"
	"net"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// HostAuthPolicy is the hot-reloadable per-domain login & sign-up policy.
//
// Stored in options["ApiduoHostAuthPolicies"] as a JSON map keyed by exact host
// ("jieapi.cn") or wildcard suffix ("*.apiduo.cn"). When a request's Host matches
// an entry, ALL login/register switches on that host come from this policy (overriding
// global password_register_enabled, global anonymous_phone_login_enabled and legacy
// per-host env lists). Hosts NOT present here keep their original behavior unchanged.
//
// Updates go through model.MutateOption("ApiduoHostAuthPolicies", ...):
//   - local process applies immediately in memory (cached by raw JSON string hash),
//   - other processes on the same DB reload within ~3s via SyncTopicOptions,
//   - zero container restarts, zero cross-domain side effects.
type HostAuthPolicy struct {
	// Login methods allowed on this host's sign-in page & endpoints:
	PasswordLogin bool `json:"password_login"`
	MobileLogin   bool `json:"mobile_login"`
	WechatLogin   bool `json:"wechat_login"`
	// Registration methods allowed for brand-new accounts on this host:
	PasswordRegister bool `json:"password_register"`
	MobileRegister   bool `json:"mobile_register"`
	WechatRegister   bool `json:"wechat_register"`
}

const HostAuthPoliciesOptionKey = "ApiduoHostAuthPolicies"

var hostAuthPolicyCache struct {
	sync.RWMutex
	raw    string
	parsed map[string]HostAuthPolicy
}

// ParseHostAuthPolicies validates and parses a JSON policy map.
// An empty string returns an empty map (no overrides).
func ParseHostAuthPolicies(raw string) (map[string]HostAuthPolicy, error) {
	out := make(map[string]HostAuthPolicy)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out, nil
	}
	if err := common.UnmarshalJsonStr(raw, &out); err != nil {
		return nil, errors.New("ApiduoHostAuthPolicies must be a valid JSON object")
	}
	norm := make(map[string]HostAuthPolicy, len(out))
	for k, v := range out {
		key, err := normalizeHostPolicyPattern(k)
		if err != nil {
			return nil, err
		}
		// At least one login method must stay enabled so users are never locked out.
		if !v.PasswordLogin && !v.MobileLogin && !v.WechatLogin {
			return nil, errors.New("host policy for " + key + " must enable at least one login method (password_login, mobile_login or wechat_login)")
		}
		if v.WechatLogin {
			// WeChat registration follows WeChat login (WeChat OAuth auto-creates first-time users
			// subject to mobile binding policy); keep explicit bool consistent.
			v.WechatRegister = true
		}
		if v.PasswordRegister && !v.PasswordLogin {
			return nil, errors.New("host policy for " + key + " cannot enable password_register while password_login is disabled")
		}
		norm[key] = v
	}
	return norm, nil
}

func normalizeHostPolicyPattern(k string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(k))
	s = strings.TrimRight(s, "/")
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		// Extract host if user pasted full URL
		rest := s[strings.Index(s, "://")+3:]
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			rest = rest[:idx]
		}
		s = rest
	}
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 253 {
		return "", errors.New("invalid host policy key")
	}
	if strings.HasPrefix(s, "*.") {
		suffix := strings.TrimPrefix(s, "*.")
		if suffix == "" || strings.Contains(suffix, "*") || strings.Contains(suffix, ":") {
			return "", errors.New("wildcard host pattern must look like *.example.com without port")
		}
		s = "*." + suffix
		return s, nil
	}
	if strings.Contains(s, "*") || strings.ContainsAny(s, " /?#@") {
		return "", errors.New("host policy key must be an exact hostname (e.g. jieapi.cn) or *.example.com")
	}
	if hostOnly, _, err := net.SplitHostPort(s); err == nil {
		s = hostOnly
	}
	s = strings.TrimSuffix(s, ".")
	return s, nil
}

// CurrentHostAuthPolicies returns the parsed policy map from common.OptionMap, cached by raw value.
func CurrentHostAuthPolicies() map[string]HostAuthPolicy {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[HostAuthPoliciesOptionKey]
	common.OptionMapRWMutex.RUnlock()

	hostAuthPolicyCache.RLock()
	if hostAuthPolicyCache.raw == raw {
		p := hostAuthPolicyCache.parsed
		hostAuthPolicyCache.RUnlock()
		return p
	}
	hostAuthPolicyCache.RUnlock()

	parsed, err := ParseHostAuthPolicies(raw)
	if err != nil {
		parsed = map[string]HostAuthPolicy{}
	}
	hostAuthPolicyCache.Lock()
	hostAuthPolicyCache.raw = raw
	hostAuthPolicyCache.parsed = parsed
	hostAuthPolicyCache.Unlock()
	return parsed
}

func normalizeRequestHostForPolicy(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

// ResolveHostAuthPolicy finds the policy matching host.
// Exact match wins; otherwise longest wildcard suffix match wins (so *.a.b.cn beats *.b.cn).
// Deterministic map iteration order via sorted wildcard lengths.
func ResolveHostAuthPolicy(host string) (HostAuthPolicy, bool) {
	h := normalizeRequestHostForPolicy(host)
	if h == "" {
		return HostAuthPolicy{}, false
	}
	policies := CurrentHostAuthPolicies()
	if p, ok := policies[h]; ok {
		return p, true
	}
	type cand struct {
		suffixLen int
		key       string
		pol       HostAuthPolicy
	}
	var matches []cand
	for key, pol := range policies {
		if strings.HasPrefix(key, "*.") {
			suffix := key[2:]
			if strings.HasSuffix(h, "."+suffix) && len(h) > len(suffix)+1 {
				matches = append(matches, cand{suffixLen: len(suffix), key: key, pol: pol})
			}
		}
	}
	if len(matches) == 0 {
		return HostAuthPolicy{}, false
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].suffixLen != matches[j].suffixLen {
			return matches[i].suffixLen > matches[j].suffixLen
		}
		return matches[i].key < matches[j].key
	})
	return matches[0].pol, true
}
