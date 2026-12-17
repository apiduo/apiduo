package common

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// NormalizeOrigin validates and canonicalizes a browser origin. Only an exact
// scheme/host/effective-port match is meaningful; paths and wildcards are not
// accepted for authentication cookie endpoints.
func NormalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || strings.ContainsAny(raw, "\r\n") {
		return "", fmt.Errorf("origin is empty or invalid")
	}
	parsedURL, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid origin: %w", err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return "", fmt.Errorf("origin scheme must be http or https")
	}
	if parsedURL.Host == "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" || (parsedURL.Path != "" && parsedURL.Path != "/") {
		return "", fmt.Errorf("origin must contain only scheme and host")
	}
	hostname := strings.ToLower(parsedURL.Hostname())
	if hostname == "" || strings.Contains(hostname, "*") {
		return "", fmt.Errorf("origin host is empty")
	}
	port := parsedURL.Port()
	normalizedHost := hostname
	if strings.Contains(hostname, ":") {
		normalizedHost = "[" + hostname + "]"
	}
	if port == "" || (parsedURL.Scheme == "http" && port == "80") || (parsedURL.Scheme == "https" && port == "443") {
		return parsedURL.Scheme + "://" + normalizedHost, nil
	}
	return parsedURL.Scheme + "://" + net.JoinHostPort(hostname, port), nil
}

/* APIDUO:coding-domain:BEGIN */
func InitSessionCookieSettings() error {
	secureRaw := strings.TrimSpace(os.Getenv("SESSION_COOKIE_SECURE"))
	trustedURLsRaw := strings.TrimSpace(os.Getenv("SESSION_COOKIE_TRUSTED_URL"))
	domainRaw := strings.TrimSpace(os.Getenv("SESSION_COOKIE_DOMAIN"))
	SessionCookieSecure = false
	SessionCookieDomain = ""
	SessionCookieTrustedURLs = nil
	if domainRaw != "" {
		if !strings.EqualFold(secureRaw, "true") {
			return fmt.Errorf("SESSION_COOKIE_DOMAIN requires SESSION_COOKIE_SECURE=true")
		}
		domain := strings.ToLower(strings.TrimPrefix(domainRaw, "."))
		if strings.ContainsAny(domain, "/:?#@% \t\r\n") || !strings.Contains(domain, ".") || len(domain) > 253 || net.ParseIP(domain) != nil {
			return fmt.Errorf("invalid SESSION_COOKIE_DOMAIN: must be a domain with at least two labels")
		}
		for _, label := range strings.Split(domain, ".") {
			if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return fmt.Errorf("invalid SESSION_COOKIE_DOMAIN: invalid label")
			}
			for _, r := range label {
				if !(r == '-' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
					return fmt.Errorf("invalid SESSION_COOKIE_DOMAIN: invalid label")
				}
			}
		}
		SessionCookieDomain = domain
	}
	if secureRaw == "" || strings.EqualFold(secureRaw, "false") {
		if trustedURLsRaw != "" {
			return fmt.Errorf("SESSION_COOKIE_TRUSTED_URL requires SESSION_COOKIE_SECURE=true")
		}
		return nil
	}
	if !strings.EqualFold(secureRaw, "true") {
		return fmt.Errorf("SESSION_COOKIE_SECURE must be true or false")
	}
	if trustedURLsRaw == "" {
		return fmt.Errorf("SESSION_COOKIE_SECURE=true requires SESSION_COOKIE_TRUSTED_URL")
	}
	trustedURLs := strings.SplitSeq(trustedURLsRaw, ",")
	for trustedURL := range trustedURLs {
		trustedURL = strings.TrimSpace(trustedURL)
		if trustedURL == "" {
			return fmt.Errorf("SESSION_COOKIE_TRUSTED_URL contains an empty URL")
		}
		normalizedOrigin, err := NormalizeOrigin(trustedURL)
		if err != nil {
			return fmt.Errorf("invalid SESSION_COOKIE_TRUSTED_URL: %w", err)
		}
		if !strings.HasPrefix(normalizedOrigin, "https://") {
			return fmt.Errorf("SESSION_COOKIE_TRUSTED_URL must contain only https URLs with hosts")
		}
		if SessionCookieDomain != "" {
			parsedOrigin, parseErr := url.Parse(normalizedOrigin)
			if parseErr != nil || !cookieDomainContains(SessionCookieDomain, parsedOrigin.Hostname()) {
				return fmt.Errorf("SESSION_COOKIE_TRUSTED_URL host is outside SESSION_COOKIE_DOMAIN")
			}
		}
		SessionCookieTrustedURLs = append(SessionCookieTrustedURLs, normalizedOrigin)
	}
	if SessionCookieDomain != "" {
		hosts, err := ApiduoCodingHosts()
		if err != nil {
			return err
		}
		for host := range hosts {
			if !cookieDomainContains(SessionCookieDomain, host) {
				return fmt.Errorf("APIDUO_CODING_HOSTS host %q is outside SESSION_COOKIE_DOMAIN", host)
			}
		}
	}
	SessionCookieSecure = true
	return nil
}

func cookieDomainContains(domain, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == domain || strings.HasSuffix(host, "."+domain)
}

/* APIDUO:coding-domain:END */
