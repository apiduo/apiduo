package service

import (
	"net"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Own file: per-host registration & anonymous-SMS policy isolation.
//
// Use case (jieapi.cn on core-4 shares ONE container/DB with tokenduo.cn):
//   - Global anonymous_phone_login_enabled stays OFF (so tokenduo.cn never shows phone login).
//   - PHONE_ONLY_REGISTER_HOSTS (or option PhoneOnlyRegisterHosts) lists exact hosts
//     where username+password self-registration is FORBIDDEN; only phone SMS or
//     WeChat may create new accounts.
//   - ANONYMOUS_PHONE_HOSTS (or option AnonymousPhoneHosts) lists exact hosts allowed
//     to use phone SMS login/registration (overrides global anonymous_phone_login_enabled
//     ONLY on those exact hosts, never on other hosts sharing the instance).
func normalizeHostListValue(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, item := range strings.Split(raw, ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if hostOnly, _, err := net.SplitHostPort(item); err == nil {
			item = hostOnly
		}
		item = strings.TrimSuffix(item, ".")
		if item != "" {
			out[item] = true
		}
	}
	return out
}

func hostInPolicyList(host, envKey, optionKey string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	merged := os.Getenv(envKey)
	common.OptionMapRWMutex.RLock()
	if v := strings.TrimSpace(common.OptionMap[optionKey]); v != "" {
		merged += "," + v
	}
	common.OptionMapRWMutex.RUnlock()
	return normalizeHostListValue(merged)[h]
}

// PhonePasswordRegisterForbidden reports whether password-based account registration
// is forbidden on the given request Host (existing users can still sign in with password).
// Priority 1: hot policy ApiduoHostAuthPolicies; Priority 2: legacy env/option allowlists.
func PhonePasswordRegisterForbidden(host string) bool {
	if pol, ok := ResolveHostAuthPolicy(host); ok {
		return !pol.PasswordRegister
	}
	return hostInPolicyList(host, "PHONE_ONLY_REGISTER_HOSTS", "PhoneOnlyRegisterHosts")
}

// AnonymousPhoneAllowedForHost reports whether phone SMS login/registration is allowed
// on the given Host even when the global anonymous_phone_login_enabled switch is off.
func AnonymousPhoneAllowedForHost(host string) bool {
	if pol, ok := ResolveHostAuthPolicy(host); ok {
		return pol.MobileLogin || pol.MobileRegister
	}
	return hostInPolicyList(host, "ANONYMOUS_PHONE_HOSTS", "AnonymousPhoneHosts")
}

// HostPasswordLoginAllowed reports whether username+password login is enabled for this request Host.
func HostPasswordLoginAllowed(host string) bool {
	if pol, ok := ResolveHostAuthPolicy(host); ok {
		return pol.PasswordLogin
	}
	return true
}
